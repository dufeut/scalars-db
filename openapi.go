package scalarsdb

import (
	"fmt"

	"github.com/dufeut/scalars-db/internal/bundle"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/openapi"
	"github.com/dufeut/scalars-db/internal/shapes"
)

// OpenAPIFor is whose view of the data an OpenAPI document has.
type OpenAPIFor string

const (
	// ForModels is the data as scalars validates it: for an API of your own.
	ForModels OpenAPIFor = "models"
	// ForTables is the data as the columns are: what PostgREST sends, and
	// Hasura with its default names.
	ForTables OpenAPIFor = "tables"
)

// OpenAPIOptions says what OpenAPI writes.
type OpenAPIOptions struct {
	// To is the version of the models; nil means the bundle's to.
	To *int
	// For is ForModels when "".
	For OpenAPIFor
}

// OpenAPI is the models of a scalars-migrations/1 bundle as an OpenAPI 3.1
// document in JSON: for each, a row as it is read, what adds one and what
// changes one. It needs no database. The same bundle and options give the same
// bytes.
func OpenAPI(raw []byte, o OpenAPIOptions) ([]byte, error) {
	switch o.For {
	case "":
		o.For = ForModels
	case ForModels, ForTables:
	default:
		return nil, fmt.Errorf("scalarsdb: OpenAPI is for %q or %q, not %q", ForModels, ForTables, o.For)
	}
	cat := catalog.Default()
	b, err := bundle.Parse(raw)
	if err != nil {
		return nil, err
	}
	if err := b.Check(cat); err != nil {
		return nil, err
	}
	first := b.Start().Version
	version, f := first, b.StartFile()
	for _, r := range b.Revisions {
		if o.To == nil || r.Version <= *o.To {
			version, f = r.Version, r.Snapshot
		}
	}
	if o.To != nil && version != *o.To {
		return nil, fmt.Errorf("the bundle has no version %d, only %d to %d", *o.To, first, b.To.Version)
	}
	all, err := shapes.Build(f, shapes.Form(o.For), cat)
	if err != nil {
		return nil, err
	}
	return openapi.Write(b.Project.Name, version, all, cat)
}
