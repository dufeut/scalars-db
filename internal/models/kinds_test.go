package models_test

import (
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
