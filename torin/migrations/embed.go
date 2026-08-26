// Package migrations holds the versioned SQL schema files. The files are
// embedded so the torin binary can bring any fresh database to the current
// schema autonomously (Zero-Config principle).
package migrations

import "embed"

// FS contains all *.sql migration files named <version>_<name>.{up,down}.sql.
//
//go:embed *.sql
var FS embed.FS
