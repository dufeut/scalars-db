package models

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
)

// The two samples of the design, with a few fields more to try things on.
const expenses = `{"$db":{"access":"workspace"},"expenses":{
	"expense":{
		"$db":{"change":{"status":["draft"]},"delete":{"status":["draft","rejected"]}},
		"title":"string",
		"amount_cents":"int32",
		"status":{"type":"enum","values":["draft","submitted","approved","rejected"],
			"$db":{"default":"draft","set":"later","moves":{"draft":["submitted"],"submitted":["draft"],"rejected":["draft"]}}},
		"closed_at":{"type":"date_time","nullable":true,"$db":{"set":"never","since":{"status":["approved","rejected"]}}}
	},
	"decision":{
		"$db":{"add":{"expense.status":["submitted"],"expense.created_by":"others"},"then":{"expense.status":"decision"},"delete":"never"},
		"expense":{"type":"link","to":"expense","$db":{"set":"once","on_delete":"cascade"}},
		"decision":{"type":"enum","values":["approved","rejected"],"$db":{"set":"once"}},
		"amount_cents":{"type":"int32","$db":{"set":"once","matches":"expense.amount_cents"}}
	}
}}`

const inspections = `{"$db":{"access":"workspace"},"inspections":{
	"template":{"title":"string","archived":{"type":"boolean","$db":{"default":false}}},
	"inspection":{
		"$db":{"add":{"template.archived":[false]},"change":{"status":["draft"]},"delete":{"status":["draft"]}},
		"template":{"type":"link","to":"template","nullable":true,"$db":{"set":"once"}},
		"status":{"type":"enum","values":["draft","finished"],
			"$db":{"default":"draft","set":"later","moves":{"draft":["finished"]},"needs":{"finished":{"answer.result":["ok","problem","not_applicable"]}}}}
	},
	"answer":{
		"$db":{"add":{"inspection.status":["draft"]},"change":{"inspection.status":["draft"]},"delete":{"inspection.status":["draft"]}},
		"inspection":{"type":"link","to":"inspection","$db":{"set":"once","on_delete":"cascade"}},
		"result":{"type":"enum","values":["ok","problem","not_applicable"],"nullable":true}
	}
}}`

// changed is a file with each old text of the pairs replaced by the new one.
func changed(t *testing.T, file string, pairs ...string) string {
	t.Helper()
	for i := 0; i+1 < len(pairs); i += 2 {
		if !strings.Contains(file, pairs[i]) {
			t.Fatalf("the sample has no %s", pairs[i])
		}
		file = strings.ReplaceAll(file, pairs[i], pairs[i+1])
	}
	return file
}

func statusOf(t *testing.T, file, d, m string) *StatusRules {
	t.Helper()
	got, err := StatusOf(obj(t, file), d, m, catalog.Default())
	if err != nil || got == nil {
		t.Fatalf("%s:%s: %v, %v", d, m, got, err)
	}
	return got
}

func TestStatusFits(t *testing.T) {
	for _, f := range []string{expenses, inspections} {
		if err := CheckDB(obj(t, f), catalog.Default()); err != nil {
			t.Error(err)
		}
	}
	draft := []Condition{{Field: "status", Values: []string{"draft"}}}
	below := []Condition{{Link: "inspection", Field: "status", Values: []string{"draft"}}}
	for _, c := range []struct {
		file, d, m string
		want       StatusRules
	}{
		{expenses, "expenses", "expense", StatusRules{
			Change: draft,
			Delete: []Condition{{Field: "status", Values: []string{"draft", "rejected"}}},
			Moves:  map[string]map[string][]string{"status": {"draft": {"submitted"}, "submitted": {"draft"}, "rejected": {"draft"}}},
			Since:  []Since{{Field: "closed_at", Status: "status", Values: []string{"approved", "rejected"}}},
		}},
		{expenses, "expenses", "decision", StatusRules{
			Add:     []Condition{{Link: "expense", Field: "status", Values: []string{"submitted"}}, {Link: "expense", Field: "created_by", Others: true}},
			Never:   true,
			Then:    &Then{Link: "expense", Status: "status", From: "decision"},
			Matches: []Match{{Field: "amount_cents", Link: "expense", Of: "amount_cents"}},
		}},
		{inspections, "inspections", "inspection", StatusRules{
			Add:    []Condition{{Link: "template", Field: "archived", Values: []string{"false"}}},
			Change: draft, Delete: draft,
			Moves: map[string]map[string][]string{"status": {"draft": {"finished"}}},
			Needs: []Need{{Status: "status", To: "finished", Below: "inspections:answer", Link: "inspection", Field: "result", Values: []string{"ok", "problem", "not_applicable"}}},
		}},
		{inspections, "inspections", "answer", StatusRules{Add: below, Change: below, Delete: below}},
		{inspections, "inspections", "template", StatusRules{}},
	} {
		if got := statusOf(t, c.file, c.d, c.m); !reflect.DeepEqual(*got, c.want) {
			t.Errorf("%s:%s\n got %+v\nwant %+v", c.d, c.m, *got, c.want)
		}
	}
	if got, err := StatusOf(obj(t, expenses), "expenses", "nope", catalog.Default()); err == nil || got == nil {
		t.Errorf("no such model: %v, %v", got, err)
	}
}

func TestStatusAlsoFits(t *testing.T) {
	const amount = `"amount_cents":"int32"`
	const matching = `"amount_cents":{"type":"int32","$db":{"set":"once","matches":"expense.amount_cents"}}`
	const matches = `"$db":{"set":"once","matches":"expense.amount_cents"`
	for name, f := range map[string]string{
		"nothing moves by hand":   changed(t, expenses, `{"draft":["submitted"],"submitted":["draft"],"rejected":["draft"]}`, `{}`),
		"a copied link":           changed(t, expenses, `"expense":{"type":"link","to":"expense",`, `"origin":{"type":"link","to":"expense"},"expense":{"type":"decision.origin",`),
		"a copied status":         changed(t, expenses, `"decision":{"type":"enum","values":["approved","rejected"],`, `"first":{"type":"enum","values":["approved","rejected"]},"decision":{"type":"decision.first",`),
		"two states for since":    changed(t, expenses, `"since":{"status":["approved","rejected"]}`, `"since":{"status":["approved"],"paid":[true]}`, `"title":"string"`, `"paid":"boolean"`),
		"a matching link":         changed(t, expenses, amount, `"amount_cents":{"type":"link","to":"expense"}`, matching, `"amount_cents":{"type":"link","to":"expense",`+matches+`}}`),
		"a matching native list":  changed(t, expenses, amount, `"amount_cents":{"type":"array","items":"int32","$db":{"store":"array"}}`, matching, `"amount_cents":{"type":"array","items":"int32",`+matches+`,"store":"array"}}`),
		"a full name in needs":    changed(t, inspections, `"answer.result"`, `"inspections:answer.result"`),
		"a many link beside it":   changed(t, inspections, `"result":{`, `"seen":{"type":"link","to":"inspection","many":true},"result":{`),
		"own, beside a status":    changed(t, expenses, `"change":{"status":["draft"]}`, `"change":{"created_by":"own","status":["draft"]}`),
		"own, and no status":      `{"$db":{"access":"workspace"},"d":{"m":{"$db":{"change":{"created_by":"own"},"delete":{"created_by":"own"}},"a":"string"}}}`,
		"own, and never deleted":  `{"$db":{"access":"workspace"},"d":{"m":{"$db":{"change":{"created_by":"own"},"delete":"never"},"a":"string"}}}`,
		"since in a shared model": `{"$db":{"access":"workspace"},"d":{"m":{"$db":{"access":"shared"},"on":"boolean","at":{"type":"date_time","nullable":true,"$db":{"since":{"on":[true]}}}}}}`,
		"since without access":    `{"d":{"m":{"on":"boolean","at":{"type":"date_time","nullable":true,"$db":{"since":{"on":[true]}}}}}}`,
	} {
		if err := CheckDB(obj(t, f), catalog.Default()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	own := changed(t, expenses, `"change":{"status":["draft"]},"delete":{"status":["draft","rejected"]}`, `"change":{"status":["draft"],"created_by":"own"},"delete":{"created_by":"own"}`)
	if got := statusOf(t, own, "expenses", "expense"); !got.ChangeOwn || !got.DeleteOwn || got.Delete != nil || !reflect.DeepEqual(got.Change, []Condition{{Field: "status", Values: []string{"draft"}}}) {
		t.Errorf("own = %+v", got)
	}
	if got := statusOf(t, expenses, "expenses", "expense"); got.ChangeOwn || got.DeleteOwn {
		t.Errorf("without own = %+v", got)
	}
	two := changed(t, expenses, `"since":{"status":["approved","rejected"]}`, `"since":{"status":["approved"],"paid":[true]}`, `"title":"string"`, `"paid":"boolean"`)
	want := []Since{{"closed_at", "status", []string{"approved"}}, {"closed_at", "paid", []string{"true"}}}
	if got := statusOf(t, two, "expenses", "expense").Since; !reflect.DeepEqual(got, want) {
		t.Errorf("since = %+v", got)
	}
}

func TestStatusRefused(t *testing.T) {
	const (
		change  = `"change":{"status":["draft"]}`
		never   = `"delete":"never"`
		moves   = `"moves":{"draft":["submitted"],"submitted":["draft"],"rejected":["draft"]}`
		then    = `"then":{"expense.status":"decision"}`
		link    = `"expense":{"type":"link","to":"expense","$db":{"set":"once","on_delete":"cascade"}}`
		amount  = `"amount_cents":{"type":"int32","$db":{"set":"once","matches":"expense.amount_cents"}}`
		since   = `"since":{"status":["approved","rejected"]}`
		added   = `"add":{"expense.status":["submitted"],"expense.created_by":"others"}`
		result  = `{"answer.result":["ok","problem","not_applicable"]}`
		belowIn = `"add":{"inspection.status":["draft"]},"change":{"inspection.status":["draft"]}`
		parent  = `"inspection":{"type":"link","to":"inspection","$db":{"set":"once","on_delete":"cascade"}}`
	)
	exp := func(pairs ...string) string { return changed(t, expenses, pairs...) }
	insp := func(pairs ...string) string { return changed(t, inspections, pairs...) }
	inModel := func(modelDB, db string) string {
		return `{"$db":{"access":"workspace"},"d":{"m":{` + modelDB + `"on":"boolean","at":` + db + `}}}`
	}
	const sinceOn = `{"type":"date_time","nullable":true,"$db":{"since":{"on":[true]}}}`
	for name, c := range map[string]struct{ file, say string }{
		// Conditions.
		"an unknown field":            {exp(change, `"change":{"nope":["draft"]}`), `expenses:expense: $db "change": there is no field "nope"`},
		"an unknown linked field":     {exp(`"expense.status":["submitted"]`, `"expense.nope":["submitted"]`), `there is no field "nope"`},
		"an unknown link":             {exp(change, `"change":{"nope.status":["draft"]}`), `there is no field "nope"`},
		"through no link":             {exp(change, `"change":{"title.status":["draft"]}`), `"title" is not a link to one row`},
		"through a many link":         {exp(change, `"change":{"all.status":["draft"]}`, `"title":"string"`, `"all":{"type":"link","to":"expense","many":true}`), `"all" is not a link to one row`},
		"two links away":              {insp(`"change":{"inspection.status":["draft"]}`, `"change":{"inspection.template.archived":[false]}`), `one link away`},
		"a nullable field":            {exp(change, `"change":{"paid":[true]}`, `"title":"string"`, `"paid":{"type":"boolean","nullable":true}`), `"paid" must be required`},
		"a list":                      {exp(change, `"change":{"tags":["a"]}`, `"title":"string"`, `"tags":{"type":"array","items":{"type":"enum","values":["a"]}}`), `"tags" is not an enum or a boolean`},
		"a string":                    {exp(change, `"change":{"title":["draft"]}`), `"title" is not an enum or a boolean`},
		"a value the enum lacks":      {exp(change, `"change":{"status":["gone"]}`), `"gone" is not a value of "status"`},
		"a text for a boolean":        {insp(`"template.archived":[false]`, `"template.archived":["false"]`), `"false" is not a value of "archived"`},
		"an empty list":               {exp(change, `"change":{"status":[]}`), `at least one value`},
		"no list":                     {exp(change, `"change":{"status":"draft"}`), `at least one value`},
		"no condition":                {exp(change, `"change":{}`), `at least one field`},
		"no object":                   {exp(change, `"change":["status"]`), `at least one field`},
		"add with an own field":       {exp(added, `"add":{"decision":["approved"]}`), `"decision" is a field of the row itself`},
		"since with a linked one":     {exp(since, `"since":{"twin.status":["approved"]}`, `"title":"string"`, `"twin":{"type":"link","to":"expense"}`), `takes only the row's own fields`},
		"others in change":            {exp(never, `"change":{"expense.created_by":"others"}`), `"others" is only for "<link>.created_by" in "add"`},
		"others of a status":          {exp(added, `"add":{"expense.status":"others"}`), `"others" is only for "<link>.created_by" in "add"`},
		"others of the row itself":    {exp(added, `"add":{"created_by":"others"}`), `"others" is only for "<link>.created_by" in "add"`},
		"another word for created_by": {exp(`"others"`, `"mine"`), `there is no field "created_by"`},
		"another word for delete":     {exp(never, `"delete":"sometimes"`), `or "never"`},
		"own in add":                  {exp(added, `"add":{"created_by":"own"}`), `expenses:decision: $db "add": "own" is only for "created_by" in "change" and "delete"`},
		"own of a linked row":         {exp(never, `"delete":{"expense.created_by":"own"}`), `expenses:decision: $db "delete": "own" is only for "created_by"`},
		"own of a status":             {exp(change, `"change":{"status":"own"}`), `"own" is only for "created_by"`},
		"others of one's own row":     {exp(change, `"change":{"created_by":"others"}`), `"others" is only for "<link>.created_by" in "add"`},
		"own in a list":               {exp(change, `"change":{"created_by":["own"]}`), `"created_by" takes only "own"`},
		"own as a boolean":            {exp(change, `"change":{"created_by":true}`), `"created_by" takes only "own"`},
		"own in a shared model":       {inModel(`"$db":{"access":"shared","change":{"created_by":"own"}},`, `"string"`), `only for a model with access "workspace"`},
		"own without access":          {`{"d":{"m":{"$db":{"delete":{"created_by":"own"}},"on":"boolean"}}}`, `only for a model with access "workspace"`},
		"never for change":            {exp(change, `"change":"never"`), `at least one field`},
		"others in a shared model": {exp(link, `"expense":{"type":"link","to":"price","$db":{"set":"once"}}`, added, `"add":{"expense.created_by":"others"}`, then+`,`, ``,
			amount, `"a":"string"`, `"decision":{`+"\n", `"price":{"$db":{"access":"shared"},"a":"string"},"decision":{`), `nobody is known to have added`},

		// moves.
		"moves from an unknown status": {exp(moves, `"moves":{"gone":["draft"]}`), `expenses:expense.status: $db "moves": "gone" is not a value of "status"`},
		"moves to an unknown status":   {exp(moves, `"moves":{"draft":["gone"]}`), `"gone" is not a value of "status"`},
		"moves to itself":              {exp(moves, `"moves":{"draft":["draft"]}`), `"draft" leads to itself`},
		"moves is no object":           {exp(moves, `"moves":["draft"]`), `for each status`},
		"moves of one text":            {exp(moves, `"moves":{"draft":"submitted"}`), `for each status`},
		"moves without later":          {exp(`"set":"later",`, ``), `needs "set": "later"`},
		"moves of a boolean":           {insp(`"archived":{"type":"boolean","$db":{"default":false}}`, `"archived":{"type":"boolean","$db":{"default":false,"set":"later","moves":{"true":["false"]}}}`), `"archived" is not an enum`},

		// needs.
		"needs for an unknown status": {insp(`"finished":{"answer.`, `"gone":{"answer.`), `inspections:inspection.status: $db "needs": "gone" is not a value of "status"`},
		"needs nothing":               {insp(result, `{}`), `at least one field`},
		"needs an unknown model":      {insp(result, `{"nope.result":["ok"]}`), `there is no model "inspections:nope"`},
		"needs an own field":          {insp(result, `{"status":["draft"]}`), `a field of a model that links here`},
		"needs an unknown field":      {insp(result, `{"answer.nope":["ok"]}`), `there is no field "nope"`},
		"needs an unknown value":      {insp(result, `{"answer.result":["good"]}`), `"good" is not a value of "result"`},
		"no link from below":          {insp(result, `{"template.archived":[false]}`), `"inspections:template" must have one link here, and has 0`},
		"two links from below":        {insp(parent, parent+`,"other":{"type":"link","to":"inspection"}`), `"inspections:answer" must have one link here, and has 2`},
		"below without add":           {insp(belowIn, `"change":{"inspection.status":["draft"]}`), `"inspections:answer" must have "add" on "inspection.status"`},
		"below without change":        {insp(belowIn, `"add":{"inspection.status":["draft"]}`), `"inspections:answer" must have "change" on "inspection.status"`},
		"below with another add":      {insp(belowIn, `"add":{"inspection.open":[true]},"change":{"inspection.status":["draft"]}`, `"template":{"type"`, `"open":"boolean","template":{"type"`), `"inspections:answer" must have "add" on "inspection.status"`},
		"below allows it":             {insp(belowIn, `"add":{"inspection.status":["draft"]},"change":{"inspection.status":["draft","finished"]}`), `"change" of "inspections:answer" allows "finished"`},

		// then.
		"then to no status":           {exp(`"values":["approved","rejected"]`, `"values":["approved","gone"]`), `expenses:decision: $db "then": "gone" is not a value of "status"`},
		"then through a nullable one": {exp(link, `"expense":{"type":"link","to":"expense","nullable":true,"$db":{"set":"once"}}`), `"expense" must be required`},
		"then through a list":         {exp(link, `"expense":{"type":"link","to":"expense","many":true}`), `is not a link to one row`},
		"then without add":            {exp(added, `"add":{"expense.created_by":"others"}`), `needs "add" on "expense.status"`},
		"then, but a needs":           {exp(moves, moves+`,"needs":{"approved":{"decision.decision":["approved"]}}`, then, `"change":{"expense.status":["submitted"]},`+then), `"approved" is a status with "needs"`},
		"then, two of them":           {exp(then, `"then":{"expense.status":"decision","expense.kind":"decision"}`), `one field of a linked row`},
		"then to an own field":        {exp(then, `"then":{"decision":"decision"}`), `one field of a linked row`},
		"then from no field":          {exp(then, `"then":{"expense.status":"nope"}`), `there is no field "nope"`},
		"then from a number":          {exp(then, `"then":{"expense.status":1}`), `one field of a linked row`},
		"then from another type":      {exp(then, `"then":{"expense.status":"amount_cents"}`), `"amount_cents" is not an enum`},
		"then, link not once":         {exp(link, `"expense":{"type":"link","to":"expense"}`), `"expense" needs "set": "once"`},
		"then, field not once":        {exp(`"values":["approved","rejected"],"$db":{"set":"once"}`, `"values":["approved","rejected"]`), `"decision" needs "set": "once"`},

		// matches and others.
		"matches, link not once": {exp(link, `"expense":{"type":"link","to":"expense"}`, added+`,`, ``, then+`,`, ``), `expenses:decision.amount_cents: $db "matches": "expense" needs "set": "once"`},
		"others, link not once":  {exp(link, `"expense":{"type":"link","to":"expense"}`, then+`,`, ``), `$db "add": "expense" needs "set": "once"`},
		"matches another type":   {exp(amount, `"amount_cents":{"type":"int64","$db":{"set":"once","matches":"expense.amount_cents"}}`), `is not of the same type`},
		"matches, not once":      {exp(amount, `"amount_cents":{"type":"int32","$db":{"matches":"expense.amount_cents"}}`), `"amount_cents" needs "set": "once"`},
		"matches in jsonb":       {exp(amount, `"amount_cents":{"type":"any","$db":{"set":"once","matches":"expense.amount_cents"}}`, `"amount_cents":"int32"`, `"amount_cents":"any"`), `one column and not as JSON`},
		"matches an own field":   {exp(`"matches":"expense.amount_cents"`, `"matches":"decision"`), `a field of a linked row`},
		"matches a number":       {exp(`"matches":"expense.amount_cents"`, `"matches":1`), `a field of a linked row`},
		"matches no field":       {exp(`"matches":"expense.amount_cents"`, `"matches":"expense.nope"`), `there is no field "nope"`},

		// since.
		"since on a date":           {exp(`"closed_at":{"type":"date_time"`, `"closed_at":{"type":"date"`), `expenses:expense.closed_at: $db "since": only a date_time`},
		"since on a required field": {exp(`"type":"date_time","nullable":true,"$db":{`, `"type":"date_time","$db":{"default":"now",`), `must be nullable`},
		"since with a default":      {exp(`"set":"never",`, `"set":"never","default":"now",`), `expenses:expense.closed_at: $db "since": it can't have a "default"`},
		"without access either":     {`{"d":{"m":{"on":"boolean","at":` + strings.Replace(sinceOn, `"since"`, `"default":"now","since"`, 1) + `}}}`, `it can't have a "default"`},
		"since given by people":     {exp(`"set":"never",`, ``), `needs "set": "never"`},

		// Models that have no such rules.
		"in a shared model":    {inModel(`"$db":{"access":"shared","change":{"on":[true]}},`, `"string"`), `only for a model with access "workspace"`},
		"in a private model":   {inModel(`"$db":{"access":"private","delete":"never"},`, `"string"`), `only for a model with access "workspace"`},
		"without access":       {`{"d":{"m":{"$db":{"change":{"on":[true]}},"on":"boolean"}}}`, `only for a model with access "workspace"`},
		"a field, no access":   {`{"d":{"m":{"to":{"type":"link","to":"m"},"a":{"type":"string","$db":{"matches":"to.a"}}}}}`, `only for a model with access "workspace"`},
		"in an embedded model": {inModel(`"$kind":"embedded","$db":{"change":{"on":[true]}},`, `"string"`), `the model has no table`},
		"in a virtual model":   {inModel(`"$kind":"virtual","$db":{"delete":"never"},`, `"string"`), `the model has no table`},
		"since in an embedded": {inModel(`"$kind":"embedded",`, sinceOn), `the model has no table`},
		"since in a virtual":   {inModel(`"$kind":"virtual",`, sinceOn), `the model has no table`},
		"a key of a field":     {inModel(`"$db":{"moves":{}},`, `"string"`), `"moves"`},
		"a key of a model":     {inModel(``, `{"type":"string","$db":{"add":{}}}`), `"add"`},
	} {
		err := CheckDB(obj(t, c.file), catalog.Default())
		var e *errs.Error
		if !errors.As(err, &e) || e.Code != errs.UnsupportedSetting || !strings.Contains(e.Message, c.say) {
			t.Errorf("%s: got %v, want unsupported_setting with %s", name, err, c.say)
		}
	}
}

// created_by is a column, not the field of that name that a link may have.
func TestOwnIsNoField(t *testing.T) {
	const file = `{"$db":{"access":"workspace"},"d":{"m":{"$db":{"change":{"created_by":"own"},"delete":{"created_by":"own"}},"created_by":{"type":"link","to":"m","nullable":true}}}}`
	if err := CheckDB(obj(t, file), catalog.Default()); err != nil {
		t.Fatal(err)
	}
	got, err := ApplyStep(obj(t, file), step(t, `{"kind":"rename_field","domain":"d","model":"m","from":"created_by","to":"author","rewrites":[]}`))
	if want := strings.Replace(file, `"created_by":{"type"`, `"author":{"type"`, 1); err != nil || text(t, got) != want {
		t.Errorf("renamed: %v\n got %s\nwant %s", err, text(t, got), want)
	}
	if _, err := ApplyStep(obj(t, file), step(t, `{"kind":"remove_field","domain":"d","model":"m","name":"created_by","definition":{"type":"link","to":"m","nullable":true},"index":0}`)); err != nil {
		t.Errorf("removed: %v", err)
	}
}

// Each rename reaches every setting that names it, in its place, and its
// reverse gives the file as it was.
func TestStatusFollowsRenames(t *testing.T) {
	rewrite := func(d, m, field, from, to string) string {
		return fmt.Sprintf(`{"at":{"domain":%q,"model":%q,"field":%q,"path":["to"]},"from":%q,"to":%q}`, d, m, field, from, to)
	}
	renameField := `"kind":"rename_field","domain":%q,"model":%q`
	const far = `{"$db":{"access":"workspace"},"work":{"job":{
			"status":{"type":"enum","values":["open","done"],"$db":{"default":"open","set":"later","needs":{"done":{"parts:item.state":["ok"],"task.state":["ok"]}}}}},
		"task":{"$db":{"add":{"job.status":["open"]},"change":{"job.status":["open"]}},"job":{"type":"link","to":"job"},"state":{"type":"enum","values":["ok"]}}},
		"parts":{"item":{"$db":{"add":{"job.status":["open"]},"change":{"job.status":["open"]}},"job":{"type":"link","to":"work:job"},"state":{"type":"enum","values":["ok"]}}}}`
	for name, c := range map[string]struct {
		file, step, from, to, rewrites string
		pairs                          []string
	}{
		"the status": {expenses, fmt.Sprintf(renameField, "expenses", "expense"), "status", "state", "",
			[]string{`{"status":`, `{"state":`, `"status":{"type"`, `"state":{"type"`, `expense.status`, `expense.state`}},
		"the status, with a result called others": {changed(t, expenses, `"expense.status":"decision"`, `"expense.status":"others"`, `"decision":{"type"`, `"others":{"type"`),
			fmt.Sprintf(renameField, "expenses", "expense"), "status", "state", "",
			[]string{`{"status":`, `{"state":`, `"status":{"type"`, `"state":{"type"`, `expense.status`, `expense.state`}},
		"the link": {expenses, fmt.Sprintf(renameField, "expenses", "decision"), "expense", "bill", "",
			[]string{`expense.status`, `bill.status`, `expense.created_by`, `bill.created_by`, `expense.amount_cents`, `bill.amount_cents`, `"expense":{"type":"link"`, `"bill":{"type":"link"`}},
		"the field of then": {expenses, fmt.Sprintf(renameField, "expenses", "decision"), "decision", "verdict", "",
			[]string{`"expense.status":"decision"`, `"expense.status":"verdict"`, `"decision":{"type"`, `"verdict":{"type"`}},
		"the amount": {expenses, fmt.Sprintf(renameField, "expenses", "expense"), "amount_cents", "cents", "",
			[]string{`"amount_cents":"int32"`, `"cents":"int32"`, `expense.amount_cents`, `expense.cents`}},
		"result": {inspections, fmt.Sprintf(renameField, "inspections", "answer"), "result", "outcome", "",
			[]string{`answer.result`, `answer.outcome`, `"result":{"type"`, `"outcome":{"type"`}},
		"the status above": {inspections, fmt.Sprintf(renameField, "inspections", "inspection"), "status", "state", "",
			[]string{`{"status":`, `{"state":`, `"status":{"type"`, `"state":{"type"`, `inspection.status`, `inspection.state`}},
		"the model below": {inspections, `"kind":"rename_model","domain":"inspections"`, "answer", "reply", "",
			[]string{`answer.result`, `reply.result`, `"answer":{`, `"reply":{`}},
		"the model above": {inspections, `"kind":"rename_model","domain":"inspections"`, "inspection", "visit", rewrite("inspections", "answer", "inspection", "inspection", "visit"),
			[]string{`"to":"inspection"`, `"to":"visit"`, `"inspection":{` + "\n", `"visit":{` + "\n"}},
		"the model with the status": {expenses, `"kind":"rename_model","domain":"expenses"`, "expense", "claim", rewrite("expenses", "decision", "expense", "expense", "claim"),
			[]string{`"to":"expense"`, `"to":"claim"`, `"expense":{` + "\n", `"claim":{` + "\n"}},
		"the model with then": {expenses, `"kind":"rename_model","domain":"expenses"`, "decision", "ruling", "",
			[]string{`"decision":{` + "\n", `"ruling":{` + "\n"}},
		"the domain": {changed(t, inspections, `answer.result`, `inspections:answer.result`), `"kind":"rename_domain"`, "inspections", "visits", "",
			[]string{`inspections:answer`, `visits:answer`, `"inspections":{`, `"visits":{`}},
		"a domain that names itself nowhere": {inspections, `"kind":"rename_domain"`, "inspections", "visits", "",
			[]string{`"inspections":{`, `"visits":{`}},
		"another domain": {far, `"kind":"rename_domain"`, "parts", "stock", "",
			[]string{`parts:item`, `stock:item`, `"parts":{`, `"stock":{`}},
		"a model of another domain": {far, `"kind":"rename_model","domain":"parts"`, "item", "piece", "",
			[]string{`parts:item`, `parts:piece`, `"item":{`, `"piece":{`}},
		"a field of another domain": {far, fmt.Sprintf(renameField, "parts", "item"), "state", "ready", "",
			[]string{`parts:item.state`, `parts:item.ready`, `{"type":"link","to":"work:job"},"state"`, `{"type":"link","to":"work:job"},"ready"`}},
		"the status of another domain": {far, fmt.Sprintf(renameField, "work", "job"), "status", "phase", "",
			[]string{`job.status`, `job.phase`, `"status":{"type"`, `"phase":{"type"`}},
	} {
		before, after := text(t, obj(t, c.file)), text(t, obj(t, changed(t, c.file, c.pairs...)))
		do := func(from, to, more string) string {
			return fmt.Sprintf(`{%s,"from":%q,"to":%q,"rewrites":[%s]%s}`, c.step, from, to, c.rewrites, more)
		}
		got, err := ApplyStep(obj(t, before), step(t, do(c.from, c.to, "")))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if text(t, got) != after {
			t.Errorf("%s:\n got %s\nwant %s", name, text(t, got), after)
		}
		if err := CheckDB(got, catalog.Default()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		back, err := ApplyStep(got, step(t, do(c.to, c.from, `,"reversed":true`)))
		if err != nil {
			t.Errorf("%s, back: %v", name, err)
			continue
		}
		if text(t, back) != before {
			t.Errorf("%s, back:\n got %s\nwant %s", name, text(t, back), before)
		}
	}
}

// A link named created_by has nothing to do with who added the row, and a
// name that is taken isn't overwritten.
func TestStatusRenameEdges(t *testing.T) {
	const rename = `{"kind":"rename_field","domain":"expenses","model":"expense","from":%q,"to":%q,"rewrites":[]}`
	f := obj(t, changed(t, expenses, `"title":"string"`, `"created_by":{"type":"link","to":"expense"}`))
	got, err := ApplyStep(f, step(t, fmt.Sprintf(rename, "created_by", "copied_from")))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text(t, got), `"expense.created_by":"others"`) {
		t.Errorf("got %s", text(t, got))
	}
	f = obj(t, changed(t, expenses, `"change":{"status":["draft"]}`, `"change":{"status":["draft"],"state":["draft"]}`))
	_, err = ApplyStep(f, step(t, fmt.Sprintf(rename, "status", "state")))
	wantInvalid(t, err, `$db "change" names "state" already`)
}

func TestStatusRemoval(t *testing.T) {
	remove := func(file, d, m, name string) error {
		f := obj(t, file)
		def, _ := getModel(f, d, m).Get(name)
		_, err := ApplyStep(f, Step{Kind: "remove_field", Domain: d, Model: m, Name: name, Definition: jsonxClone(def)})
		return err
	}
	alone := changed(t, expenses, `"$db":{"change":{"status":["draft"]},"delete":{"status":["draft","rejected"]}},`, ``, `,"since":{"status":["approved","rejected"]}`, ``)
	onlyThen := changed(t, alone, `"expense.status":["submitted"],`, ``, `"expense.status":"decision"`, `"expense.status":"others"`, `"decision":{"type"`, `"others":{"type"`)
	for _, c := range []struct{ file, d, m, field, say string }{
		{onlyThen, "expenses", "expense", "status", `"expenses:decision" uses it in "then"; change that first`},
		{alone, "expenses", "expense", "status", `"expenses:decision" uses it in "add"; change that first`},
		{expenses, "expenses", "expense", "status", `"expenses:expense" uses it in "change"; change that first`},
		{expenses, "expenses", "expense", "amount_cents", `"expenses:decision.amount_cents" uses it in "matches"; change that first`},
		{expenses, "expenses", "decision", "decision", `"expenses:decision" uses it in "then"; change that first`},
		{expenses, "expenses", "decision", "expense", `"expenses:decision" uses it in "add"; change that first`},
		{inspections, "inspections", "answer", "result", `"inspections:inspection.status" uses it in "needs"; change that first`},
	} {
		wantInvalid(t, remove(c.file, c.d, c.m, c.field), c.say)
	}
	for _, c := range []struct{ file, d, m, field string }{
		{expenses, "expenses", "expense", "title"},
		{expenses, "expenses", "expense", "closed_at"}, // its own setting goes with it
		{expenses, "expenses", "decision", "amount_cents"},
		{`{"d":{"task":{"up":{"type":"link","to":"task"},"status":{"type":"enum","values":["a"],"$db":{"needs":{"a":{"task.status":["a"]}}}}}}}`, "d", "task", "status"},
	} {
		if err := remove(c.file, c.d, c.m, c.field); err != nil {
			t.Errorf("%s.%s: %v", c.m, c.field, err)
		}
	}
}

// A then on a status that a needs looks at may make a row ready, but never undo
// that: the row above may have its status by then.
func TestThenUnderNeeds(t *testing.T) {
	file := func(from, says, needs string) string {
		return fmt.Sprintf(`{"$db":{"access":"workspace"},"d":{"decision":{"$db":{"add":{"item.status":%s},"then":{"item.status":"says"}},
				"item":{"type":"link","to":"item","$db":{"set":"once"}},"says":{"type":"enum","values":%s,"$db":{"set":"once"}}},
			"item":{"$db":{"add":{"order.status":["open"]},"change":{"order.status":["open"]}},"order":{"type":"link","to":"x:order"},
				"status":{"type":"enum","values":["submitted","approved","rejected","paid"]}}},
			"x":{"order":{"status":{"type":"enum","values":["open","done","sent"],"$db":{"needs":%s}}}}}`, from, says, needs)
	}
	const approved = `{"done":{"d:item.status":["approved","paid"]}}`
	for name, f := range map[string]string{
		"makes it ready":      file(`["submitted"]`, `["approved","rejected"]`, approved),
		"from ready to ready": file(`["submitted","approved"]`, `["approved","paid"]`, approved),
	} {
		if err := CheckDB(obj(t, f), catalog.Default()); err != nil || statusOf(t, f, "d", "decision").Then == nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, f := range map[string]string{
		"undoes it":            file(`["submitted","approved"]`, `["approved","rejected"]`, approved),
		"undoes the later one": file(`["submitted","paid"]`, `["approved"]`, `{"done":{"d:item.status":["approved","paid"]},"sent":{"d:item.status":["paid"]}}`),
	} {
		err := CheckDB(obj(t, f), catalog.Default())
		var e *errs.Error
		if !errors.As(err, &e) || e.Code != errs.UnsupportedSetting || !strings.HasPrefix(e.Message, `d:decision: $db "then": `) || !strings.Contains(e.Message, `"needs" of "x:order.status"`) {
			t.Errorf("%s: %v", name, err)
		}
		// Between two steps it is this one that counts as none.
		if got := statusOf(t, f, "d", "decision"); got.Then != nil || len(got.Add) != 1 {
			t.Errorf("%s: %+v", name, got)
		}
		if got := statusOf(t, f, "x", "order"); len(got.Needs) == 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

const pages = `{"$db":{"access":"workspace"},"wiki":{
	"page":{
		"title":"string",
		"body":"text",
		"position":"int32",
		"links":{"type":"link","to":"page","many":true},
		"updated_at":{"type":"date_time","$db":{"set":"never","last_change":["title","body"]}},
		"updated_by":{"type":"string","nullable":true,"$db":{"set":"never","last_change":["title","body"]}},
		"touched_at":{"type":"date_time","nullable":true,"$db":{"set":"never","last_change":"any"}}
	}
}}`

func TestLastChange(t *testing.T) {
	text2 := []string{"title", "body"}
	want := []LastChange{{"updated_at", false, text2}, {"updated_by", true, text2}, {"touched_at", false, nil}}
	if err := CheckDB(obj(t, pages), catalog.Default()); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(t, pages, "wiki", "page").Last; !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
	for name, f := range map[string]string{
		"without access":    `{"d":{"m":{"a":"string","at":{"type":"date_time","$db":{"last_change":["a"]}}}}}`,
		"in a shared model": `{"$db":{"access":"workspace"},"d":{"m":{"$db":{"access":"shared"},"a":"string","at":{"type":"date_time","$db":{"last_change":"any"}}}}}`,
		"a link to one":     changed(t, pages, `["title","body"]`, `["up"]`, `"position":"int32"`, `"up":{"type":"link","to":"page","nullable":true}`),
	} {
		if err := CheckDB(obj(t, f), catalog.Default()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	const at, by = `"updated_at":{"type":"date_time","$db":{"set":"never","last_change":["title","body"]}}`, `"updated_by":{"type":"string","nullable":true,"$db":{"set":"never","last_change":["title","body"]}}`
	for _, c := range []struct{ old, new, say string }{
		{at, `"updated_at":{"type":"date","nullable":true,"$db":{"set":"never","last_change":["title"]}}`, `only a date_time or a string can have it`},
		{by, `"updated_by":{"type":"string","$db":{"set":"never","last_change":["title"]}}`, `must be nullable`},
		{at, `"updated_at":{"type":"date_time","$db":{"last_change":["title"]}}`, `needs "set": "never"`},
		{at, `"updated_at":{"type":"date_time","$db":{"set":"never","default":"now","last_change":["title"]}}`, `can't have a "default"`},
		{at, `"updated_at":{"type":"date_time","nullable":true,"$db":{"set":"never","since":{"ok":[true]},"last_change":["title"]}},"ok":"boolean"`, `can't have a "since"`},
		{by, `"updated_by":{"type":"string","nullable":true,"$db":{"set":"never","person":"member","last_change":["title"]}}`, `can't have a "person"`},
		{at, `"updated_at":{"type":"date_time","$db":{"set":"never","last_change":["nope"]}}`, `there is no field "nope"`},
		{at, `"updated_at":{"type":"date_time","$db":{"set":"never","last_change":["links"]}}`, `"links" is a link to many`},
		{at, `"updated_at":{"type":"date_time","$db":{"set":"never","last_change":["updated_at"]}}`, `"updated_at" is filled in by the database`},
		{at, `"updated_at":{"type":"date_time","$db":{"set":"never","last_change":["touched_at"]}}`, `"touched_at" is filled in by the database`},
		{at, `"updated_at":{"type":"date_time","$db":{"set":"never","last_change":["title","title"]}}`, `"title" is twice in it`},
		{at, `"updated_at":{"type":"date_time","$db":{"set":"never","last_change":[]}}`, `it must be a list of fields, or "any"`},
		{at, `"updated_at":{"type":"date_time","$db":{"set":"never","last_change":"all"}}`, `it must be a list of fields, or "any"`},
	} {
		err := CheckDB(obj(t, changed(t, pages, c.old, c.new)), catalog.Default())
		var e *errs.Error
		if !errors.As(err, &e) || e.Code != errs.UnsupportedSetting || !strings.Contains(e.Message, c.say) || !strings.HasPrefix(e.Message, "wiki:page.updated_") {
			t.Errorf("%s: got %v, want %s", c.new, err, c.say)
		}
	}
	if err := CheckDB(obj(t, `{"d":{"m":{"a":"string","by":{"type":"string","nullable":true,"$db":{"last_change":["a"]}}}}}`), catalog.Default()); err == nil || !strings.Contains(err.Error(), "nobody is known") {
		t.Errorf("a person without access: %v", err)
	}

	rename := `{"kind":"rename_field","domain":"wiki","model":"page","from":%q,"to":%q,"rewrites":[]%s}`
	before := text(t, obj(t, pages))
	got, err := ApplyStep(obj(t, pages), step(t, fmt.Sprintf(rename, "body", "content", "")))
	if err != nil {
		t.Fatal(err)
	}
	if s := text(t, got); strings.Count(s, `["title","content"]`) != 2 || strings.Contains(s, `"body"`) {
		t.Errorf("renamed: %s", s)
	}
	back, err := ApplyStep(got, step(t, fmt.Sprintf(rename, "content", "body", `,"reversed":true`)))
	if err != nil || text(t, back) != before {
		t.Errorf("back: %v, %s", err, text(t, back))
	}
	f := obj(t, pages)
	_, err = ApplyStep(f, Step{Kind: "remove_field", Domain: "wiki", Model: "page", Name: "body", Definition: "text"})
	wantInvalid(t, err, `"wiki:page.updated_at" uses it in "last_change"; change that first`)
}

// Between two steps a setting may not fit; it then counts as none.
func TestStatusBetweenSteps(t *testing.T) {
	f := changed(t, expenses, `["draft","submitted","approved","rejected"]`, `["draft","sent","approved","rejected"]`)
	if got := statusOf(t, f, "expenses", "decision"); got.Add != nil || got.Then != nil || !got.Never || len(got.Matches) != 1 {
		t.Errorf("decision: %+v", got)
	}
	if got := statusOf(t, f, "expenses", "expense"); len(got.Moves) != 0 || len(got.Change) != 1 || len(got.Since) != 1 {
		t.Errorf("expense: %+v", got)
	}
	err := CheckDB(obj(t, f), catalog.Default())
	if err == nil || !strings.Contains(err.Error(), `"submitted" is not a value of "status"`) {
		t.Errorf("the end of a version: %v", err)
	}
	// What a setting of another model asks for is gone.
	f = changed(t, inspections, `"add":{"inspection.status":["draft"]},`, ``)
	if got := statusOf(t, f, "inspections", "inspection"); got.Needs != nil || len(got.Change) != 1 {
		t.Errorf("inspection: %+v", got)
	}
}

func TestSetDBStatus(t *testing.T) {
	const model = `"target":{"level":"model","domain":"d","model":"m"},"key":%q`
	const field = `"target":{"level":"field","domain":"d","model":"m","field":"f"},"key":%q`
	set := func(target, key, change string) string {
		return `{"kind":"set_db",` + fmt.Sprintf(target, key) + `,` + change + `}`
	}
	for _, c := range []struct{ target, key, one, two string }{
		{model, "add", `{"l.s":["a"]}`, `{"l.s":["a","b"],"l.created_by":"others"}`},
		{model, "change", `{"s":["a"]}`, `{"l.s":[false]}`},
		{model, "delete", `{"s":["a"]}`, `"never"`},
		{model, "change", `{"created_by":"own"}`, `{"s":["a"],"created_by":"own"}`},
		{model, "then", `{"l.s":"f"}`, `{"l.t":"f"}`},
		{field, "moves", `{}`, `{"a":["b"]}`},
		{field, "needs", `{"a":{"x.y":["b"]}}`, `{"a":{"d:x.y":["b"]}}`},
		{field, "matches", `"l.a"`, `"l.b"`},
		{field, "since", `{"s":["a"]}`, `{"s":["b"]}`},
		{field, "last_change", `["a","b"]`, `"any"`},
		{field, "required_when", `{"s":["a"]}`, `{"s":["a"],"g":"given"}`},
		{field, "only_when", `{"g":"given"}`, `{"s":[true]}`},
	} {
		file := func(v string) string {
			switch {
			case v == "":
				return `{"d":{"m":{"f":"string"}}}`
			case c.target == model:
				return `{"d":{"m":{"$db":{"` + c.key + `":` + v + `},"f":"string"}}}`
			}
			return `{"d":{"m":{"f":{"type":"string","$db":{"` + c.key + `":` + v + `}}}}}`
		}
		for _, s := range []struct{ from, to, change string }{
			{"", c.one, `"to":` + c.one}, {c.one, c.two, `"from":` + c.one + `,"to":` + c.two}, {c.two, "", `"from":` + c.two},
		} {
			got, err := ApplyStep(obj(t, file(s.from)), step(t, set(c.target, c.key, s.change)))
			if err != nil {
				t.Errorf("%s, %s: %v", c.key, s.change, err)
			} else if text(t, got) != file(s.to) {
				t.Errorf("%s, %s: got %s", c.key, s.change, text(t, got))
			}
		}
	}
	for _, s := range []string{
		set(model, "unique", `"to":{"a":["b"]}`), set(model, "access", `"to":{"a":["b"]}`), set(field, "set", `"to":{"a":["b"]}`),
		set(field, "matches", `"to":{"a":["b"]}`), set(field, "default", `"to":{"a":["b"]}`),
		set(model, "add", `"to":["a"]`), set(model, "add", `"to":"never"`), set(model, "then", `"to":"f"`),
		set(model, "delete", `"to":"sometimes"`), set(model, "delete", `"to":true`),
		set(field, "moves", `"to":"a"`), set(field, "needs", `"to":["a"]`), set(field, "since", `"to":"s"`),
		set(field, "required_when", `"to":"s"`), set(field, "only_when", `"to":["s"]`), set(model, "only_when", `"to":{"s":["a"]}`),
		set(field, "last_change", `"to":"all"`), set(field, "last_change", `"to":[]`), set(field, "last_change", `"to":[["a","b"]]`),
	} {
		_, err := ParseStep(obj(t, s))
		var e *errs.Error
		if !errors.As(err, &e) || e.Code != errs.InvalidBundle {
			t.Errorf("%s: got %v", s, err)
		}
	}
	// A rename changes the file, not the step that made the setting, also in
	// one run, where no copy is made between the steps.
	change := step(t, set(model, "change", `"to":{"f":["a"]}`))
	rename := step(t, `{"kind":"rename_field","domain":"d","model":"m","from":"f","to":"g","rewrites":[]}`)
	got, _, err := ApplyRun(obj(t, `{"d":{"m":{"f":"string"}}}`), []Step{change, rename})
	if err != nil {
		t.Fatal(err)
	}
	if s := text(t, got); s != `{"d":{"m":{"$db":{"change":{"g":["a"]}},"g":"string"}}}` {
		t.Errorf("got %s", s)
	}
	if s := mustMarshal(change.To); s != `{"f":["a"]}` {
		t.Errorf("the step changed: %s", s)
	}
}
