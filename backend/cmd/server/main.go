// Command server is the FleetOps backend entrypoint.
//
// WHY THIS FILE EXISTS: Go convention puts each runnable binary under
// cmd/<name>/main.go. Everything under internal/ is library code that this
// binary wires together. Keeping main tiny means the interesting logic
// lives in packages that can be unit-tested; main just does plumbing:
// read config -> connect to DB -> migrate -> start HTTP server -> wait for
// shutdown signal.
package main

import (
	// "context" carries deadlines and cancellation signals across API
	// boundaries — Go's standard way to say "stop what you're doing".
	"context"
	// "errors" gives us errors.New and errors.Is for creating/comparing errors.
	"errors"
	// "log/slog" is the stdlib structured logger (Go 1.21+). Structured =
	// key/value pairs instead of free text, so logs are machine-parseable.
	"log/slog"
	// "net/http" is the stdlib HTTP server — production-grade on its own.
	"net/http"
	// "os" for environment variables, stdout, and exit codes.
	"os"
	// "os/signal" lets us react to Ctrl-C / docker stop instead of dying abruptly.
	"os/signal"
	// "syscall" names the specific signals (SIGINT, SIGTERM) we care about.
	"syscall"
	// "time" for timeout durations.
	"time"

	// Our own packages. The module path (from go.mod) + directory = import path.
	"github.com/harineek24/fleetops/backend/internal/api"   // HTTP routes/handlers
	"github.com/harineek24/fleetops/backend/internal/store" // DB access layer
	"github.com/harineek24/fleetops/backend/migrations"     // embedded .sql files
)

// main is the process entrypoint. Go calls exactly this function on startup.
func main() {
	// Replace the default text logger with a JSON logger writing to stdout.
	// WHY: containers capture stdout; JSON logs can be grepped/ingested by
	// Loki/Datadog/etc. without fragile regex parsing. Costs nothing now,
	// pays off the moment this runs anywhere real.
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))

	// Delegate all real work to run() and translate its error into an exit
	// code here — see run's comment for why.
	if err := run(); err != nil {
		// Log the fatal error with structure ("error" key) then exit non-zero
		// so Docker/Kubernetes knows the process failed and can restart it.
		slog.Error("fatal", "error", err)
		os.Exit(1)
	}
}

// run holds the real startup logic and returns an error instead of exiting.
// WHY NOT PUT THIS IN main: os.Exit skips deferred functions (like our DB
// close below). By returning an error up to main, every `defer` in run()
// executes before the process exits. This "func main calls func run" shape
// is a very common Go pattern.
func run() error {
	// signal.NotifyContext gives us a context that is automatically
	// cancelled when the process receives SIGINT (Ctrl-C) or SIGTERM
	// (what `docker stop` and Kubernetes send before killing a container).
	// Anything long-running below hangs off this ctx, so one signal
	// cleanly unwinds the whole program.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	// stop() releases the signal registration; defer runs it when run() returns.
	defer stop()

	// ---- Configuration ----
	// Config comes from environment variables because that's the container
	// convention (12-factor): docker-compose.yml sets these per environment,
	// and the same image runs unchanged in dev/staging/prod.
	databaseURL := os.Getenv("DATABASE_URL")
	// Fail fast and loudly if required config is missing — a server that
	// starts without a database would just error on every request anyway.
	if databaseURL == "" {
		return errors.New("DATABASE_URL environment variable is required")
	}
	// PORT is optional with a sensible default, so `go run ./cmd/server`
	// works locally with only DATABASE_URL set.
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	// ---- Database ----
	// Open connects AND verifies with a ping (with retries — see store.Open).
	st, err := store.Open(ctx, databaseURL)
	if err != nil {
		// %w-wrapped errors from store already carry context; just bubble up.
		return err
	}
	// defer = "run this when run() returns, no matter how". Guarantees the
	// connection pool closes on any exit path.
	defer st.Close()
	slog.Info("connected to database")

	// Apply any pending schema migrations from the embedded SQL files.
	// WHY ON STARTUP: for a single-instance app this is the simplest thing
	// that works — the binary is always running against the schema it
	// expects. (Multi-replica deployments usually run migrations as a
	// separate job to avoid racing; a fine upgrade later.)
	if err := st.Migrate(ctx, migrations.FS); err != nil {
		return err
	}

	// ---- HTTP server ----
	// We build the server explicitly instead of http.ListenAndServe(...)
	// because the struct form lets us set timeouts and call Shutdown later.
	srv := &http.Server{
		Addr:    ":" + port,        // e.g. ":8080" = all interfaces, port 8080
		Handler: api.NewRouter(st), // the chi router with all our routes
		// Without this, a client that opens a connection and sends headers
		// byte-by-byte could hold a goroutine forever (slowloris attack).
		ReadHeaderTimeout: 5 * time.Second,
	}

	// ListenAndServe blocks forever, so it must run in its own goroutine
	// (a lightweight thread — `go f()` starts one) while the main goroutine
	// waits for a shutdown signal below.
	// The channel (buffered, size 1) is how the goroutine reports a startup
	// failure (e.g. port already in use) back to us.
	errCh := make(chan error, 1)
	go func() {
		slog.Info("http server listening", "addr", srv.Addr)
		// http.ErrServerClosed is what ListenAndServe returns after a clean
		// Shutdown — that's expected, not an error, so we filter it out.
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	// select blocks until ONE of its cases is ready — here: either the
	// server died (errCh) or we got a shutdown signal (ctx.Done()).
	select {
	case err := <-errCh:
		// Server failed to start or crashed; propagate the reason.
		return err
	case <-ctx.Done():
		// Signal received. Graceful shutdown: stop accepting new
		// connections, let in-flight requests finish, up to a 10s budget.
		slog.Info("shutting down")
		// Fresh context (NOT the cancelled ctx!) with its own deadline —
		// using the cancelled ctx would abort Shutdown immediately.
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}
