// Package contract embeds the bundle format: its JSON Schema, the $db
// settings catalogue and the sample bundles.
package contract

import (
	"embed"
)

// Schema is the JSON Schema of a migrations bundle.
//
//go:embed scalars-migrations-1.schema.json
var Schema []byte

// DBSettings is the language-neutral $db catalogue.
//
//go:embed db-settings.json
var DBSettings []byte

// DBCases are models files with settings, and which one is refused where, for
// everybody who checks them: see README.md.
//
//go:embed db-cases.json
var DBCases []byte

// RolesSchema is the JSON Schema of a scalars-roles/1 file.
//
//go:embed scalars-roles-1.schema.json
var RolesSchema []byte

// RolesExample is a scalars-roles/1 file.
//
//go:embed scalars-roles-1.example.json
var RolesExample []byte

// FrontSchema is the JSON Schema of a scalars-front/1 file.
//
//go:embed scalars-front-1.schema.json
var FrontSchema []byte

// Examples holds the sample bundles at examples/<name>.migrations.json.
//
//go:embed examples/*.migrations.json
var Examples embed.FS
