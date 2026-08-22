// Package migrations embeds the SQL migration files into the binary via
// go:embed, so the container image doesn't need to ship loose .sql files —
// the compiled server carries its own schema.
package migrations

import "embed"

// FS holds every .sql file in this directory. The store's Migrate applies
// them in lexical filename order (0001_..., 0002_...).
//
//go:embed *.sql
var FS embed.FS
