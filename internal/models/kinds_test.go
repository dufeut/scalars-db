package models_test

import (
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/models"
)

// A link written without its target is for the physical schema to refuse.
func TestCheckKindsTakesABareLink(t *testing.T) {
	v, err := jsonx.Decode([]byte(`{"d":{"a":{"up":"link","ups":{"type":"list","items":"link"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := models.CheckKinds(v.(*jsonx.Object), catalog.Default()); err != nil {
		t.Error(err)
	}
}

func TestCheckKindsReadsTheTargetOfACopy(t *testing.T) {
	f := objectOf(t, `{"a":{"e":{"$kind":"embedded","n":"int32"},"o":{"n":"int32"},"m":{"x":{"type":"link","to":"o"},"y":{"type":"m.x","to":"e"}}}}`)
	if err := models.CheckKinds(f, catalog.Default()); err == nil || !strings.Contains(err.Error(), "a:m.y: links to a:e, which has no table") {
		t.Errorf("got %v", err)
	}
}
