package errs

import (
	"errors"
	"testing"
)

func TestErrorFormatAndUnwrap(t *testing.T) {
	cause := errors.New("boom")
	e := New(SQLFailed, "step %d failed", 3)
	e.Err = cause
	if e.Error() != "sql_failed: step 3 failed" {
		t.Errorf("got %q", e.Error())
	}
	if !errors.Is(e, cause) {
		t.Error("Unwrap should expose cause")
	}
}
