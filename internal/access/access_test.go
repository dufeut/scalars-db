package access

import "testing"

func TestTooOld(t *testing.T) {
	for have, old := range map[int]bool{
		160015: true, 160016: false, 160020: false,
		170011: true, 170012: false,
		180006: true, 180007: false,
		190000: false, 200001: false,
	} {
		if got := MinServer(have) > have; got != old {
			t.Errorf("%d: too old %v, want %v", have, got, old)
		}
	}
}
