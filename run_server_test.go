package scalarsdb

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/dufeut/scalars-db/internal/errs"
)

func TestServerRefusal(t *testing.T) {
	for _, c := range []struct {
		have, need int
		refuse     bool
	}{
		{150010, 0, true},
		{159999, 0, true},
		{160000, 0, false},
		{170004, 0, false},
		{170004, 180000, true},
		{180001, 180000, false},
	} {
		err := serverRefusal(c.have, c.need, 3)
		var e *errs.Error
		if got := errors.As(err, &e) && e.Code == errs.UnsupportedServer; got != c.refuse {
			t.Errorf("have %d need %d: refused=%v (%v), want %v", c.have, c.need, got, err, c.refuse)
		}
	}
}

func TestResultJSONRevisionsNeverNull(t *testing.T) {
	b, err := json.Marshal(&Result{Action: Status})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(b); got != `{"action":"status","current":0,"revisions":[]}` {
		t.Errorf("got %s", got)
	}
	b, _ = json.Marshal(Result{Action: Apply, Revisions: []RevisionResult{{Version: 1, State: StateApplied}}})
	var back Result
	if err := json.Unmarshal(b, &back); err != nil || len(back.Revisions) != 1 || back.Revisions[0].Version != 1 {
		t.Errorf("round trip: %s %+v %v", b, back, err)
	}
}
