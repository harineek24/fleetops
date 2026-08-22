// Package store is the persistence layer — the ONLY code allowed to talk
// to Postgres.
//
// WHY A DEDICATED PACKAGE: handlers and the poller call methods like
// st.ListNodes(...) (coming in Phase 3) and never see SQL. That keeps SQL
// in one reviewable place and lets us change how storage works without
// touching the rest of the app.
//
// WHY database/sql AND NOT AN ORM: an ORM (like GORM) hides the SQL, which
// is exactly what we don't want in a learning project on top of a schema we
// hand-wrote. Plain database/sql + hand-written queries is the idiomatic
// Go middle ground. (sqlc — which generates type-safe Go from SQL files —
// is the step up if the query count grows; the tradeoff is a codegen step.)
package store

import (
	"context"      // cancellation/timeouts for DB calls
	"database/sql" // stdlib database interface (driver-agnostic)
	"fmt"          // error wrapping with %w
	"log/slog"     // structured logging
	"time"         // retry intervals

	// The underscore import runs the package's init() WITHOUT importing any
	// of its names. pgx's stdlib shim registers itself as a database/sql
	// driver named "pgx" — that registration side effect is all we need.
	// WHY pgx: it's the actively maintained Postgres driver (lib/pq is in
	// maintenance mode). We use it through database/sql rather than its
	// native API because the stdlib interface is boring, portable, and
	// plenty for this project.
	_ "github.com/jackc/pgx/v5/stdlib"
)

// Store wraps the SQL connection pool. Every part of the app that needs
// data receives a *Store (pointer, so they all share the one pool).
type Store struct {
	// *sql.DB is not "a connection" — it's a thread-safe POOL of
	// connections that opens/reuses them as needed. One per process.
	DB *sql.DB
}

// Open connects to Postgres and verifies the connection, retrying for up
// to ~60s before giving up.
//
// WHY RETRY: in Docker Compose the backend and Postgres start together.
// Even with a healthcheck-gated depends_on, a database that's restarting
// or slow on first boot shouldn't crash-loop the backend — waiting a few
// seconds is the right behavior.
func Open(ctx context.Context, databaseURL string) (*Store, error) {
	// sql.Open does NOT touch the network — it only parses the URL and
	// prepares the pool. Real I/O first happens on Ping below.
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		// %w wraps the underlying error so callers can inspect it with
		// errors.Is/As while our message adds context. Standard Go idiom.
		return nil, fmt.Errorf("parse database url: %w", err)
	}

	// Pool limits. Defaults are unlimited open connections, which can
	// stampede a small Postgres. Modest caps are fine for one service.
	db.SetMaxOpenConns(10)                 // hard cap on simultaneous conns
	db.SetMaxIdleConns(5)                  // how many to keep warm
	db.SetConnMaxIdleTime(5 * time.Minute) // recycle idle conns eventually

	const (
		maxWait  = 60 * time.Second // total patience before failing startup
		interval = 2 * time.Second  // pause between attempts
	)
	deadline := time.Now().Add(maxWait)
	// Bare `for` = infinite loop; we exit via return.
	for {
		// Each ping gets its own short timeout so one hung attempt can't
		// eat the whole retry budget.
		pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err = db.PingContext(pingCtx)
		cancel() // release the timer immediately (defer would pile up in a loop)
		if err == nil {
			// Connected and verified — hand back the wrapped pool.
			return &Store{DB: db}, nil
		}
		// Give up if we're past the deadline or the app is shutting down
		// (ctx.Err() != nil means the parent context was cancelled).
		if time.Now().After(deadline) || ctx.Err() != nil {
			db.Close() // don't leak the pool on the failure path
			return nil, fmt.Errorf("database unreachable after %s: %w", maxWait, err)
		}
		slog.Info("database not ready, retrying", "error", err)
		// Wait `interval`, but wake immediately if a shutdown signal
		// arrives — that's what select over the two channels does.
		select {
		case <-time.After(interval): // timer fired: loop and retry
		case <-ctx.Done(): // Ctrl-C during startup: stop waiting
			db.Close()
			return nil, ctx.Err()
		}
	}
}

// Close releases the connection pool. Called via defer in main's run().
func (s *Store) Close() error {
	return s.DB.Close()
}
