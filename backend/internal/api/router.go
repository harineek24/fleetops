// Package api owns the HTTP layer: routing, handlers, and JSON encoding.
//
// WHY chi: it's a thin router over the stdlib — handlers are plain
// http.HandlerFunc, no framework-specific types leak into our code, and
// we get URL params + middleware for ~zero cost. gin would also work but
// brings its own context type and rendering stack; for learning Go, staying
// close to net/http is the better trade.
//
// Phase 1 only wires up the health check; the /api/v1 resource routes
// (nodes, tickets, events, power actions) land in Phase 3.
package api

import (
	"context"       // per-request timeout for the DB ping
	"encoding/json" // JSON serialization
	"log/slog"      // structured logging
	"net/http"      // handler/server types
	"time"          // timeout durations

	"github.com/go-chi/chi/v5"            // the router
	"github.com/go-chi/chi/v5/middleware" // stock middleware (logging, recovery, ...)

	"github.com/harineek24/fleetops/backend/internal/store" // DB layer
)

// NewRouter builds the full route tree for the service.
//
// WHY PASS THE STORE AS A PARAMETER ("constructor injection") instead of a
// package-level global: dependencies are explicit, tests can hand a
// handler a fake store, and there's no hidden init-order magic.
func NewRouter(st *store.Store) http.Handler {
	// A chi router IS an http.Handler, so it plugs straight into http.Server.
	r := chi.NewRouter()

	// Middleware wrap every request in order:
	r.Use(middleware.RequestID)                 // tags each request with an ID for log correlation
	r.Use(middleware.Logger)                    // one line per request: method, path, status, duration
	r.Use(middleware.Recoverer)                 // catches panics in handlers -> 500, instead of killing the process
	r.Use(middleware.Timeout(30 * time.Second)) // cancels the request context after 30s

	// Liveness endpoint (see handler below for what it checks).
	r.Get("/healthz", handleHealthz(st))

	// Phase 3 will mount the real resource routes here, namespaced under
	// /api/v1 so breaking changes can someday ship as /api/v2:
	// r.Route("/api/v1", func(r chi.Router) { ... })

	return r
}

// handleHealthz reports service health.
//
// WHY THE CLOSURE SHAPE (func returning a func): the outer call captures
// dependencies (st) once at router-build time; the inner func is the actual
// per-request handler. This is the standard stdlib-style alternative to
// putting handlers as methods on a server struct — either is fine; pick one
// and stay consistent.
//
// WHY PING THE DB and not just return 200: "process is up" and "service
// can do useful work" are different facts. Compose healthchecks and k8s
// probes hit this endpoint; if Postgres is unreachable we WANT to be
// reported unhealthy so orchestrators/alerting notice.
func handleHealthz(st *store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Bound the ping tightly — a health check must answer fast, and a
		// hung DB shouldn't turn into a hung health endpoint.
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		if err := st.DB.PingContext(ctx); err != nil {
			// 503 Service Unavailable is the conventional "temporarily
			// unhealthy" status that healthcheckers understand.
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{
				"status": "unhealthy",
				"error":  "database unreachable",
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}
}

// writeJSON is the single choke point for serializing responses, so the
// Content-Type header, status code ordering, and encode-error handling are
// consistent for every endpoint we add later.
func writeJSON(w http.ResponseWriter, status int, v any) {
	// Headers must be set BEFORE WriteHeader — after that they're locked in.
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// Encode streams JSON straight to the response writer.
	if err := json.NewEncoder(w).Encode(v); err != nil {
		// Too late to change the status code (headers already sent) —
		// logging is the only useful thing left to do.
		slog.Error("encode response", "error", err)
	}
}
