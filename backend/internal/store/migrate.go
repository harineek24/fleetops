package store

import (
	"context" // pass cancellation into DB calls
	"fmt"     // error wrapping
	"io/fs"   // the filesystem INTERFACE — works for real dirs and embedded files alike
	"log/slog"
	"sort" // deterministic ordering of migration files
)

// Migrate applies every *.sql file in fsys, in lexical filename order,
// skipping ones already applied. Applied versions are tracked in a
// schema_migrations table, so running this on every startup is a no-op
// once the schema is current.
//
// WHY HAND-ROLLED (~50 lines) INSTEAD OF A LIBRARY like golang-migrate:
// our needs are tiny — forward-only migrations, applied at startup, read
// from files embedded in the binary. A library adds CLI tooling, down
// migrations, and many drivers we don't need; this loop is small enough
// to read in one sitting and debug with print statements. If we ever need
// rollbacks or migrations decoupled from deploys, swapping a library in
// is easy because the .sql files are already the standard shape.
//
// WHY fs.FS AS THE PARAMETER TYPE: main passes migrations.FS (an embed.FS),
// but a test could pass a temp directory (os.DirFS) or an in-memory fake.
// Accepting the interface, not the concrete type, is what makes that work.
func (s *Store) Migrate(ctx context.Context, fsys fs.FS) error {
	// Bookkeeping table must exist before we can check anything else.
	// IF NOT EXISTS makes this safe to run every time.
	_, err := s.DB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version    TEXT PRIMARY KEY,                  -- the filename, e.g. 0001_init.sql
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now() -- when it ran (for humans debugging)
		)`)
	if err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	// Find all .sql files at the root of the provided filesystem.
	files, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return fmt.Errorf("list migrations: %w", err)
	}
	// Sort by name so numeric prefixes (0001_..., 0002_...) define the
	// order. Glob doesn't guarantee ordering; migrations MUST be ordered.
	sort.Strings(files)

	// Apply each not-yet-applied file, in order.
	for _, name := range files {
		// Has this version already run? EXISTS returns a single boolean.
		var applied bool
		err := s.DB.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)`,
			name).Scan(&applied) // Scan copies the result column into our variable
		if err != nil {
			return fmt.Errorf("check migration %s: %w", name, err)
		}
		if applied {
			continue // already done in a previous run — skip silently
		}

		// Read the SQL text out of the (embedded) filesystem.
		sqlBytes, err := fs.ReadFile(fsys, name)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", name, err)
		}

		// Run the migration inside a transaction.
		// WHY: Postgres supports transactional DDL (rare among databases!),
		// so if any statement in the file fails, the rollback leaves the
		// schema exactly as it was — never half-migrated.
		tx, err := s.DB.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin migration %s: %w", name, err)
		}
		// Execute the whole file. pgx sends it as one script; multiple
		// statements separated by semicolons are fine.
		if _, err := tx.ExecContext(ctx, string(sqlBytes)); err != nil {
			tx.Rollback() // undo everything from this file
			return fmt.Errorf("apply migration %s: %w", name, err)
		}
		// Record the version INSIDE the same transaction, so "schema
		// changed" and "version recorded" commit or roll back together.
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO schema_migrations (version) VALUES ($1)`, name); err != nil {
			tx.Rollback()
			return fmt.Errorf("record migration %s: %w", name, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %s: %w", name, err)
		}
		slog.Info("applied migration", "version", name)
	}
	return nil // all files applied (or were already applied)
}
