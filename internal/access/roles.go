package access

import (
	"regexp"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

// Roles is a scalars-roles/1 file.
type Roles struct {
	names  []string
	rights []Right
}

// Right is what a role may do with the models a pattern names: "domain:model",
// "domain:*", "*", "$members" or "$workspace". No action takes away what a
// wider pattern gives. Own are those of Actions that are only for rows the
// person added; both are in the order of Actions, never nil.
type Right struct {
	Role, Model string
	Actions     []string
	Own         []string
}

// Names are the roles, sorted.
func (r *Roles) Names() []string { return r.names }

// Rights are sorted by role, then model.
func (r *Roles) Rights() []Right { return r.rights }

const rolesFormat = "scalars-roles/1"

// Actions are all there are, in the order they are written.
var Actions = []string{"read", "add", "change", "delete"}

var (
	actionWords = map[string][]string{"read": Actions[:1], "write": Actions[:3], "full": Actions, "none": {}}
	roleName    = regexp.MustCompile(`^[a-z0-9_]{1,63}$`)
	rightModel  = regexp.MustCompile(`^([a-z][a-z0-9_]*:([a-z][a-z0-9_]*|\*)|\*|\$members|\$workspace)$`)
)

func badRoles(format string, args ...any) error { return errs.New(errs.InvalidRoles, format, args...) }

// ParseRoles reads a scalars-roles/1 file. Whether its models exist is for
// the database to say.
func ParseRoles(raw []byte) (*Roles, error) {
	v, err := jsonx.Decode(raw)
	if err != nil {
		return nil, badRoles("the roles file is not JSON: %v", err)
	}
	top, _ := v.(*jsonx.Object)
	if top == nil {
		return nil, badRoles("the roles file must be a JSON object")
	}
	if f, _ := top.Get("format"); f != any(rolesFormat) {
		return nil, badRoles("format must be %q", rolesFormat)
	}
	for _, k := range top.Keys() {
		if k != "format" && k != "roles" && k != "$schema" {
			return nil, badRoles("unknown key %q", k)
		}
	}
	rv, _ := top.Get("roles")
	roles, _ := rv.(*jsonx.Object)
	if roles == nil {
		return nil, badRoles("roles must be an object: role name to what it may do")
	}
	out := &Roles{names: slices.Sorted(slices.Values(roles.Keys()))}
	for _, name := range out.names {
		if name == "owner" {
			return nil, badRoles("the role owner always exists and may do everything; it can't be in the file")
		}
		if !roleName.MatchString(name) {
			return nil, badRoles("role %q: a name is 1 to 63 of a-z, 0-9 and _", name)
		}
		v, _ := roles.Get(name)
		lines, _ := v.(*jsonx.Object)
		if lines == nil {
			return nil, badRoles("%s: what it may do must be an object: model to actions", name)
		}
		for _, model := range slices.Sorted(slices.Values(lines.Keys())) {
			if !rightModel.MatchString(model) {
				return nil, badRoles("%s: %q is not domain:model, domain:*, *, $members or $workspace", name, model)
			}
			a, _ := lines.Get(model)
			actions, own, why := readActions(model, a)
			if why != "" {
				return nil, badRoles("%s: %s: %s", name, model, why)
			}
			out.rights = append(out.rights, Right{name, model, actions, own})
		}
	}
	return out, nil
}

// readActions reads a line about model: a short word, or whose rows for each
// action.
func readActions(model string, v any) (actions, own []string, why string) {
	own = []string{}
	if word, ok := v.(string); ok {
		if a, known := actionWords[word]; known {
			return a, own, ""
		}
		return nil, nil, quoted(v) + " is not read, write, full, none or an object"
	}
	if _, ok := v.([]any); ok {
		return nil, nil, `a list is now an object: { "read": "all", "delete": "own" }`
	}
	o, ok := v.(*jsonx.Object)
	if !ok {
		return nil, nil, "must be read, write, full, none or an object"
	}
	if o.Len() == 0 {
		return nil, nil, `an empty object; write "none"`
	}
	for _, k := range o.Keys() {
		if !slices.Contains(Actions, k) {
			return nil, nil, "an action is read, add, change or delete, not " + quoted(k)
		}
	}
	read, _ := o.Get("read")
	for _, a := range Actions {
		whose, there := o.Get(a)
		switch {
		case !there:
			continue
		case whose != any("all") && whose != any("own"):
			return nil, nil, a + ` is for "all" or "own" rows, not ` + quoted(whose)
		case whose == any("own") && a == "add":
			return nil, nil, `add is only "all": whoever adds a row makes it their own`
		case whose == any("own") && strings.HasPrefix(model, "$"):
			return nil, nil, `these have no rows of one's own, so only "all"`
		case (a == "change" || a == "delete") && read != any("all") && read != whose:
			return nil, nil, a + " reaches further than read: one can only change rows one may see"
		}
		actions = append(actions, a)
		if whose == any("own") {
			own = append(own, a)
		}
	}
	return actions, own, ""
}

func quoted(v any) string {
	b, err := jsonx.Marshal(v)
	if err != nil {
		return "that"
	}
	return string(b)
}

// Of is what a person with these roles may do with model, as the database
// decides it: the closest line of each role, and one role that allows it is
// enough. "owner" may do everything.
func (r *Roles) Of(roles []string, model string) []string {
	may, _ := r.of(roles, model)
	return may
}

// OwnOnly are those of Of that are only for rows the person added: no role
// allows them for all.
func (r *Roles) OwnOnly(roles []string, model string) []string {
	_, own := r.of(roles, model)
	return own
}

func (r *Roles) of(roles []string, model string) (may, own []string) {
	domain, _, _ := strings.Cut(model, ":")
	patterns := []string{model, domain + ":*", "*"}
	if strings.HasPrefix(model, "$") {
		patterns = patterns[:1]
	}
	some, all := map[string]bool{}, map[string]bool{}
	for _, role := range roles {
		if role == "owner" {
			return Actions, nil
		}
		for _, p := range patterns {
			i := slices.IndexFunc(r.rights, func(x Right) bool { return x.Role == role && x.Model == p })
			if i < 0 {
				continue
			}
			for _, a := range r.rights[i].Actions {
				some[a] = true
				all[a] = all[a] || !slices.Contains(r.rights[i].Own, a)
			}
			break
		}
	}
	for _, a := range Actions {
		if some[a] {
			may = append(may, a)
			if !all[a] {
				own = append(own, a)
			}
		}
	}
	return may, own
}
