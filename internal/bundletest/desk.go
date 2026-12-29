package bundletest

import (
	"fmt"
	"strings"

	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/models"
)

// Make writes a bundle from an empty file whose versions have these up and
// down steps, as JSON lists. It panics on steps that do not apply: they are
// part of a test.
func Make(project string, versions ...[2]string) []byte {
	must := func(err error) {
		if err != nil {
			panic(fmt.Sprintf("bundletest: %v", err))
		}
	}
	file := jsonx.NewObject()
	var revs []string
	for i, v := range versions {
		list, err := jsonx.Decode([]byte(v[0]))
		must(err)
		for _, o := range list.([]any) {
			s, err := models.ParseStep(o.(*jsonx.Object))
			must(err)
			file, err = models.ApplyStep(file, s)
			must(err)
		}
		snapshot, err := jsonx.Marshal(file)
		must(err)
		down, err := jsonx.Decode([]byte(v[1]))
		must(err)
		marks := func(n int) string { return "[" + strings.TrimSuffix(strings.Repeat("[],", n), ",") + "]" }
		revs = append(revs, fmt.Sprintf(`{"revision":"%03d","version":%d,"name":"v%d","message":"v%d","createdAt":"2026-01-01T00:00:00.000Z",
			"scalarsVersion":"0.13.0","hasProblems":false,"up":%s,"down":%s,"risk":{"up":%s,"down":%s},"snapshot":%s,"checksum":""}`,
			i+1, i+1, i+1, i+1, v[0], v[1], marks(len(list.([]any))), marks(len(down.([]any))), snapshot))
	}
	out, err := Rechain([]byte(fmt.Sprintf(`{"format":"scalars-migrations/1","project":{"id":%q,"name":%q},"from":null,"to":{"version":%d,"checksum":""},"base":{},"revisions":[%s]}`,
		project, project, len(versions), strings.Join(revs, ","))))
	must(err)
	return out
}

const (
	deskProject = `{"kind":"set_db","target":{"level":"project"},"key":"access","%[1]s":"workspace"},
		{"kind":"set_db","target":{"level":"project"},"key":"id_default","%[1]s":"uuidv7"}`
	deskRef = `{"nation":{"$db":{"access":"shared","unique":["code"]},"code":"country","name":"string"}}`
	deskOps = `{"vault":{"$db":{"access":"private"},"text":"string","about":{"type":"link","to":"ref:nation"}}}`
	deskCRM = `{
		"customer":{"$db":{"unique":["email"]},"name":"string","email":"email",
			"credit":{"type":"decimal","precision":12,"scale":2,"gte":"0","nullable":true},
			"country":{"type":"link","to":"ref:nation"},"sells_in":{"type":"link","to":"ref:nation","many":true}},
		"contact":{"name":"string","customer":{"type":"link","to":"customer","$db":{"on_delete":"cascade"}}}}`
	deskDesk = `{
		"ticket":{"$db":{"unique":[["year","number"]]},"title":"string","year":"int32","number":"int32",
			"status":{"type":"enum","values":["open","closed"]},
			"customer":{"type":"link","to":"crm:customer","nullable":true,"$db":{"on_delete":"set_null"}},
			"assignee":{"type":"string","nullable":true,"$db":{"person":"member"}},
			"tags":{"type":"link","to":"tag","many":true}},
		"tag":{"name":"string"}}`
	deskNote = `{"kind":"%s","domain":"%s","name":"note","index":2,"definition":{"text":"string","case":{"type":"link","to":"case","$db":{"on_delete":"cascade"}}}}`
	deskTags = `{"kind":"%s","domain":"help","model":"case","name":"tags","definition":{"type":"link","to":"tag","many":true},"index":%d}`
	deskTag  = `{"kind":"%s","domain":"help","name":"tag","definition":{"name":"string"},"index":1}`
	deskEnum = `{"kind":"change_field","domain":"help","model":"case","name":"status","from":{"type":"enum","values":[%s]},"to":{"type":"enum","values":[%s]}}`
	deskPrio = `{"kind":"%s","domain":"desk","model":"case","name":"priority","definition":"int32","index":%d%s}`
)

// Desk is a help desk with access by workspace: a shared, a private and
// workspace models, with every sort of link, a person and an enum.
//
// Version 2 renames desk:ticket to desk:case and adds a required field with a
// backfill; 3 adds a model, renames the domain desk to help and drops its tag;
// 4 adds a value to the enum, so it can't be rolled back.
func Desk() []byte {
	domain := func(kind, name, contents string) string {
		return fmt.Sprintf(`{"kind":"%s","name":"%s","contents":%s}`, kind, name, contents)
	}
	list := func(steps ...string) string { return "[" + strings.Join(steps, ",") + "]" }
	return Make("desk",
		[2]string{
			list(fmt.Sprintf(deskProject, "to"), domain("add_domain", "ref", deskRef), domain("add_domain", "ops", deskOps), domain("add_domain", "crm", deskCRM), domain("add_domain", "desk", deskDesk)),
			list(domain("remove_domain", "desk", deskDesk), domain("remove_domain", "crm", deskCRM), domain("remove_domain", "ops", deskOps), domain("remove_domain", "ref", deskRef), fmt.Sprintf(deskProject, "from")),
		},
		[2]string{
			list(`{"kind":"rename_model","domain":"desk","from":"ticket","to":"case","rewrites":[]}`, fmt.Sprintf(deskPrio, "add_field", 7, `,"backfill":3`)),
			list(fmt.Sprintf(deskPrio, "remove_field", 7, ""), `{"kind":"rename_model","domain":"desk","from":"case","to":"ticket","rewrites":[],"reversed":true}`),
		},
		[2]string{
			list(fmt.Sprintf(deskNote, "add_model", "desk"), `{"kind":"rename_domain","from":"desk","to":"help","rewrites":[]}`, fmt.Sprintf(deskTags, "remove_field", 6), fmt.Sprintf(deskTag, "remove_model")),
			list(fmt.Sprintf(deskTag, "add_model"), fmt.Sprintf(deskTags, "add_field", 6), `{"kind":"rename_domain","from":"help","to":"desk","rewrites":[],"reversed":true}`, fmt.Sprintf(deskNote, "remove_model", "desk")),
		},
		[2]string{
			list(fmt.Sprintf(deskEnum, `"open","closed"`, `"open","waiting","closed"`)),
			list(fmt.Sprintf(deskEnum, `"open","waiting","closed"`, `"open","closed"`)),
		},
	)
}
