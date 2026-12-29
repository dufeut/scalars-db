package physical_test

import (
	"testing"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/physical"
)

func TestAuthorColumn(t *testing.T) {
	sc := build(t, accessFile(`,"x":{"m":{"type":"link","to":"w","many":true}}`))
	eq(t, "created_by", table(t, sc, "d:x").Columns[1], &physical.Column{Key: physical.AuthorKey, Name: "created_by", Type: "text", Default: "scalars_api.signed_in()"})
	for _, k := range []string{"d:x.m", "d:s", "d:p"} {
		if table(t, sc, k).Column(physical.AuthorKey) != nil {
			t.Errorf("%s has created_by", k)
		}
	}
	for _, c := range table(t, sc, "d:w").Columns {
		eq(t, c.Name, c.Platform(), c.Name == "workspace_id" || c.Name == "created_by" || c.Name == "id")
	}
}

func TestAuthorTaken(t *testing.T) {
	buildErr(t, accessFile(`,"e":{"$kind":"embedded","by":"string"},"x":{"created":{"type":"e","$db":{"store":"columns"}}}`), errs.InvalidBundle, "created_by")
}

func TestSet(t *testing.T) {
	sc := build(t, accessFile(`,"e":{"$kind":"embedded","a":"string","b":"string"},"x":{
		"free":"string",
		"once":{"type":"string","$db":{"set":"once"}},
		"link":{"type":"link","to":"w","$db":{"set":"once"}},
		"later":{"type":"string","nullable":true,"$db":{"set":"later"}},
		"never":{"type":"string","nullable":true,"$db":{"set":"never"}},
		"early":{"type":"string","$db":{"set":"later"}},
		"cols":{"type":"e","$db":{"store":"columns","set":"once"}}}`))
	x := table(t, sc, "d:x")
	for k, want := range map[string]string{"id": "", "free": "", "once": "once", "link": "once", "later": "later", "never": "never",
		"early": "", "cols.a": "once", "cols.b": "once"} { // early is one that may only be between two steps
		eq(t, k, column(t, x, k).Set, want)
	}
}
