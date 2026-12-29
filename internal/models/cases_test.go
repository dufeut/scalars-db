package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/contract"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
)

// The cases that schema-studio is held to as well: the verdict is the same, and
// about the same setting at the same place.
func TestDBCases(t *testing.T) {
	var cases []struct {
		Name    string
		Models  json.RawMessage
		Refused *struct{ At, Setting string }
	}
	if err := json.Unmarshal(contract.DBCases, &cases); err != nil || len(cases) < 250 {
		t.Fatalf("%d cases, %v", len(cases), err)
	}
	named := map[string]bool{}
	for _, c := range cases {
		err := CheckDB(obj(t, string(c.Models)), catalog.Default())
		if c.Refused == nil {
			if err != nil {
				t.Errorf("%s: %v", c.Name, err)
			}
			continue
		}
		named[c.Refused.Setting] = true
		at := c.Refused.At
		if at == "" {
			at = "the project"
		}
		var e *errs.Error
		if !errors.As(err, &e) || e.Code != errs.UnsupportedSetting {
			t.Errorf("%s: got %v", c.Name, err)
			continue
		}
		setting := fmt.Sprintf("$db %q", c.Refused.Setting)
		ok := strings.HasPrefix(e.Message, at+": "+setting) || // a rule on it
			strings.HasPrefix(e.Message, setting+" = ") && strings.Contains(e.Message, " is not supported at "+at) ||
			c.Refused.Setting == "access" && strings.HasPrefix(e.Message, at+": ") && !strings.Contains(e.Message, "$db ") // what access does to a link or a name
		if !ok {
			t.Errorf("%s: got %v, want %s of %s", c.Name, err, setting, at)
		}
	}
	for _, level := range []map[string]any{keys(settings().Model), keys(settings().Field)} {
		for key := range level {
			if !named[key] {
				t.Errorf("no case refuses %q", key)
			}
		}
	}
}

func keys[V any](m map[string]V) map[string]any {
	out := map[string]any{}
	for k := range m {
		out[k] = nil
	}
	return out
}
