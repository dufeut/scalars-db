//go:build integration

package openapi

import (
	"context"
	"fmt"
	"testing"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/shapes"
	"github.com/dufeut/scalars-db/internal/testdb"
)

// Every example of every type, as Postgres writes it to JSON, fits what the
// file says of a column.
func TestColumnsAnswer(t *testing.T) {
	for name, server := range map[string]string{"pg16": "SCALARS_DB_TEST_URL", "pg18": "SCALARS_DB_TEST_URL_18"} {
		t.Run(name, func(t *testing.T) {
			pool, ctx, cat := testdb.New(t, server), context.Background(), catalog.Default()
			if _, err := pool.Exec(ctx, catalog.SQL()); err != nil {
				t.Fatal(err)
			}
			for _, typ := range cat.Sorted() {
				if typ.Name == "enum" || typ.Name == "array" {
					continue // these need settings; TestKinds and TestHTTPOpenAPI have them
				}
				doc := text(t, fmt.Sprintf(`{"a":{"m":{"x":%q}}}`, typ.Name), shapes.ForTables)
				column, _, err := cat.Column(typ, nil, `"x"`, true)
				if err != nil {
					t.Fatal(err)
				}
				given := "$1::text"
				switch typ.Name {
				case "binary":
					given = "decode($1::text, 'base64')"
				case "sha256":
					given = "decode($1::text, 'hex')"
				}
				for _, example := range typ.Examples {
					var got string
					if err := pool.QueryRow(ctx, "SELECT to_json("+given+"::"+column+")::text", example).Scan(&got); err != nil {
						t.Errorf("%s, %s: %v", typ.Name, example, err)
						continue
					}
					try(t, doc, "AM/properties/x", got, true)
				}
			}
		})
	}
}
