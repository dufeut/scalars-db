package models

import (
	"fmt"
	"strings"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

// renameKey is the Studio's renameKey: it refuses a missing key and an
// existing target (a rename onto itself is a no-op).
func renameKey(o *jsonx.Object, from, to string) error {
	if !has(o, from) {
		return fmt.Errorf("renameKey: no key %q", from)
	}
	if from == to {
		return nil
	}
	if has(o, to) {
		return fmt.Errorf("renameKey: key %q already exists", to)
	}
	o.Rename(from, to)
	return nil
}

func getIn(node any, path []any) (any, bool) {
	cur := node
	for _, k := range path {
		switch c := cur.(type) {
		case *jsonx.Object:
			key, ok := k.(string)
			if !ok {
				return nil, false
			}
			v, found := c.Get(key)
			if !found {
				return nil, false
			}
			cur = v
		case []any:
			i, ok := k.(int)
			if !ok || i < 0 || i >= len(c) {
				return nil, false
			}
			cur = c[i]
		default:
			return nil, false
		}
	}
	return cur, true
}

// setIn sets the value at path inside node, which the caller owns, and
// returns the new node (value itself when path is empty).
func setIn(node any, path []any, value string) any {
	if len(path) == 0 {
		return value
	}
	switch c := node.(type) {
	case *jsonx.Object:
		key := path[0].(string)
		v, _ := c.Get(key)
		c.Set(key, setIn(v, path[1:], value))
	case []any:
		i := path[0].(int)
		c[i] = setIn(c[i], path[1:], value)
	}
	return node
}

func siteName(rw Rewrite) string {
	parts := make([]string, len(rw.Path))
	for i, p := range rw.Path {
		parts[i] = fmt.Sprint(p)
	}
	return fmt.Sprintf("%s:%s.%s[%s]", rw.Domain, rw.Model, rw.Field, strings.Join(parts, "."))
}

// applyRewrites changes the references in place (f is the caller's copy).
// "forward" turns From into To; otherwise To back into From.
func applyRewrites(f *jsonx.Object, rewrites []Rewrite, forward bool) error {
	for _, rw := range rewrites {
		def, err := modelOf(f, rw.Domain, rw.Model)
		if err != nil || !has(def, rw.Field) {
			return fmt.Errorf("applyRewrites: missing site %s", siteName(rw))
		}
		expected, value := rw.To, rw.From
		if forward {
			expected, value = rw.From, rw.To
		}
		fd, _ := def.Get(rw.Field)
		if got, ok := getIn(fd, rw.Path); !ok || got != any(expected) {
			return fmt.Errorf("applyRewrites: site %s does not hold %q", siteName(rw), expected)
		}
		def.Set(rw.Field, setIn(fd, rw.Path, value))
	}
	return nil
}

// renameAndRewrite: forward renames then rewrites; reversed undoes the
// rewrites (the file still has the forward names) then renames. No rewrite
// lists the names in $db, so those are found here.
func renameAndRewrite(f *jsonx.Object, s Step, what string, rename func() error) error {
	run := func() error {
		if err := renameInStatus(f, s); err != nil {
			return err
		}
		if s.Reversed {
			if err := applyRewrites(f, s.Rewrites, false); err != nil {
				return err
			}
			return rename()
		}
		if err := rename(); err != nil {
			return err
		}
		return applyRewrites(f, s.Rewrites, true)
	}
	// As the Studio's guard: a step error passes through as it is; any other
	// error is prefixed with what was being done.
	err := run()
	if _, isStep := err.(*errs.Error); err == nil || isStep {
		return err
	}
	return bad("%s: %v", what, err)
}
