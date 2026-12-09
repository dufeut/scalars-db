package physical

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode/utf8"
)

// maxIdent is Postgres's identifier limit in bytes (NAMEDATALEN - 1).
const maxIdent = 63

// Ident returns s as a Postgres identifier: unchanged up to 63 bytes, else its
// first 54 bytes (cut at a UTF-8 boundary) + "_" + the first 8 hex chars of
// sha256(s), so a long name stays distinct and stable.
func Ident(s string) string {
	if len(s) <= maxIdent {
		return s
	}
	cut := 54
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	sum := sha256.Sum256([]byte(s))
	return s[:cut] + "_" + hex.EncodeToString(sum[:])[:8]
}

// Quote double-quotes an identifier, doubling any quote inside it.
func Quote(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// QName is the quoted, schema-qualified name: "s"."n", or "n" with no schema.
func QName(schema, name string) string {
	if schema == "" {
		return Quote(name)
	}
	return Quote(schema) + "." + Quote(name)
}

// PrimaryKeyName is the name of a table's primary key: <table>_pkey.
func PrimaryKeyName(table string) string { return Ident(table + "_pkey") }

// CheckName is the name of a column's CHECK: <table>_<column>_check.
func CheckName(table, column string) string { return constraintName(table, column, "check") }

func constraintName(table, column, suffix string) string {
	return Ident(table + "_" + column + "_" + suffix)
}
