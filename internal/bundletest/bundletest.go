// Package bundletest holds helpers for tests that edit bundles.
package bundletest

import (
	"fmt"

	"github.com/dufeut/scalars-db/internal/bundle"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

// Rechain recomputes every revision checksum of a raw bundle, sets
// to.checksum to the last one and returns the re-marshalled JSON.
func Rechain(raw []byte) ([]byte, error) {
	v, err := jsonx.Decode(raw)
	if err != nil {
		return nil, err
	}
	top, ok := v.(*jsonx.Object)
	if !ok {
		return nil, fmt.Errorf("bundletest: a bundle is a JSON object")
	}
	prev := "genesis"
	for _, k := range []string{"baseline", "from"} {
		if ref, ok := get(top, k); ok {
			cs, _ := ref.Get("checksum")
			s, isStr := cs.(string)
			if !isStr {
				return nil, fmt.Errorf("bundletest: %s.checksum is not a string", k)
			}
			prev = s
		}
	}
	revs, _ := top.Get("revisions")
	list, _ := revs.([]any)
	for i, rv := range list {
		ro, ok := rv.(*jsonx.Object)
		if !ok {
			return nil, fmt.Errorf("bundletest: revisions[%d] is not an object", i)
		}
		sum, err := bundle.ContentChecksum(ro, prev)
		if err != nil {
			return nil, err
		}
		ro.Set("checksum", sum)
		prev = sum
	}
	to, ok := get(top, "to")
	if !ok {
		return nil, fmt.Errorf("bundletest: no to")
	}
	to.Set("checksum", prev)
	return jsonx.Marshal(top)
}

func get(o *jsonx.Object, k string) (*jsonx.Object, bool) {
	v, _ := o.Get(k)
	r, ok := v.(*jsonx.Object)
	return r, ok
}
