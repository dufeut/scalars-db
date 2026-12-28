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

// RolesSchema is the JSON Schema of a scalars-roles/1 file.
//
//go:embed scalars-roles-1.schema.json
var RolesSchema []byte

// Examples holds the sample bundles at examples/<name>.migrations.json, and a
// roles file.
//
//go:embed examples/*.migrations.json examples/desk.roles.json
var Examples embed.FS
