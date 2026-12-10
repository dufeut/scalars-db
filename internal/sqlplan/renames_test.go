package sqlplan

import (
	"reflect"
	"testing"
)

func TestOrderedRenames(t *testing.T) {
	run := func(pairs ...[2]string) []string {
		var got []string
		var rs []rename
		for _, p := range pairs {
			rs = append(rs, rename{p[0], p[1], func(from, to string) { got = append(got, from+">"+to) }})
		}
		ordered(rs)
		return got
	}
	// No clash: the order is kept and no-op renames are dropped.
	if got := run([2]string{"a", "b"}, [2]string{"c", "c"}, [2]string{"d", "e"}); !reflect.DeepEqual(got, []string{"a>b", "d>e"}) {
		t.Errorf("plain: %v", got)
	}
	// A chain waits for the name to be freed.
	if got := run([2]string{"a", "b"}, [2]string{"b", "c"}); !reflect.DeepEqual(got, []string{"b>c", "a>b"}) {
		t.Errorf("chain: %v", got)
	}
	// A swap goes through a temporary name.
	if got := run([2]string{"a", "b"}, [2]string{"b", "a"}); !reflect.DeepEqual(got, []string{"a>scalars_tmp1_b", "b>a", "scalars_tmp1_b>b"}) {
		t.Errorf("swap: %v", got)
	}
}
