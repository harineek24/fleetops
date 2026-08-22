# FleetOps

A fleet lifecycle management tool: it polls a simulated hardware vendor API
(DMTF Redfish — the real out-of-band management protocol behind Dell iDRAC,
HPE iLO, etc.), normalizes each server's power/health state into a clean
internal `Node` model, persists it in Postgres, and exposes a REST API +
React dashboard for viewing fleet status and running ticket-based repair
workflows against unhealthy nodes.

## Why this project exists

Fleet/hardware engineering teams live at the seam between messy vendor
hardware-management APIs and the clean tooling operators actually use. This
project recreates that seam end-to-end, deliberately small enough to build
solo but touching every layer of the real job:

- **Vendor API integration** — consuming an API whose shape we don't
  control (Redfish's verbose, deeply nested JSON), including writing *back*
  to it (power actions), which is the harder half of any integration.
- **Normalization** — one adapter package translates vendor JSON into our
  flat internal model, so the rest of the codebase never learns what
  Redfish looks like. This "adapter at the boundary" pattern is the core
  architectural idea of the whole project.
- **Go backend, React/TypeScript frontend, Postgres, containers,
  observability** — the standard infrastructure-tooling stack.

## Architecture (data flows left to right)

```
┌──────────────┐   poll/30s   ┌─────────────────────────┐        ┌──────────┐
│ Redfish mock │◄────────────►│  Go backend             │        │ React    │
│ (fake BMCs,  │  normalize   │  ┌───────┐  ┌────────┐  │  REST  │ dashboard│
│  vendor API) │              │  │poller │─►│Postgres│  │◄──────►│ (Phase 4)│
│              │◄─────────────│  └───────┘  └────────┘  │        └──────────┘
└──────────────┘ power actions│   REST API, /healthz,   │
                 (write-back) │   /metrics (Phase 5)    │
                              └─────────────────────────┘
```

1. **Redfish mock (vendor hardware)** — DMTF's official Redfish Mockup
   Server container pretends to be a rack of servers, each with power
   state, health, and identity, served over HTTP exactly like a real
   iDRAC/iLO would.
2. **Poller (Phase 2)** — a background goroutine polls each known endpoint
   every ~30s, translates the Redfish JSON into our `Node` struct, upserts
   it, and writes an `event_logs` row whenever state changes — giving us
   state-transition history for free.
3. **Persistence** — Postgres stores `nodes`, `tickets`, `event_logs`,
   `technicians`. Only the backend's `store` package touches the DB.
4. **REST API (Phase 3)** — list/filter nodes, node detail + events,
   ticket CRUD, manual re-sync, and power actions forwarded *through* our
   API to the Redfish mock.
5. **Dashboard (Phase 4)** — React + TypeScript: fleet table with health
   badges, node detail with event history and reboot/open-ticket buttons,
   tickets board.
6. **Observability (Phase 5, optional)** — Prometheus metrics + Grafana.

## Repo layout

```
fleetops/
├── backend/
│   ├── cmd/server/main.go      # entrypoint: config -> DB -> migrate -> HTTP
│   ├── internal/
│   │   ├── api/                # HTTP layer: chi router, handlers, JSON helpers
│   │   ├── store/              # persistence: pool management + migration runner
│   │   ├── models/             # internal domain types (the "clean shapes")
│   │   ├── redfish/            # (Phase 2) vendor adapter
│   │   └── poller/             # (Phase 2) background sync loop
│   ├── migrations/             # SQL schema, embedded into the binary via go:embed
│   └── Dockerfile              # multi-stage: golang builder -> tiny alpine runtime
├── frontend/                   # Phase 1: nginx placeholder; Phase 4: Vite+React+TS
├── docker-compose.yml          # redfish-mock + postgres + backend + frontend
└── README.md
```

## Key design decisions (and why)

- **`net/http` + chi, no big framework** — chi is a thin router over the
  standard library; handlers stay plain `http.HandlerFunc`, nothing
  framework-specific leaks into our code.
- **`database/sql` + hand-written SQL, no ORM** — the SQL stays visible and
  reviewable. If the query count grows, `sqlc` (generates type-safe Go from
  SQL) is the natural upgrade; an ORM never is, for a project whose point
  is understanding the data layer.
- **Hand-rolled ~50-line migration runner** — we only need forward-only,
  run-on-startup migrations from embedded files. A library (golang-migrate)
  adds CLI tooling and rollbacks we don't need yet, at the cost of a
  dependency nobody here has read.
- **Migrations embedded via `go:embed`** — the compiled binary carries its
  own schema; the container image has no loose `.sql` files to keep in sync.
- **Postgres enums for states** — the DB rejects invalid values at write
  time, and the labels map 1:1 to typed Go string constants in `models`.
- **`/healthz` pings the DB** — "process up" and "can do useful work" are
  different facts; orchestrator healthchecks should see the second one.

## Running it

```bash
docker compose up --build
```

| Service      | URL                                  | What you should see            |
|--------------|--------------------------------------|--------------------------------|
| Backend      | http://localhost:8080/healthz        | `{"status":"ok"}`              |
| Redfish mock | http://localhost:8000/redfish/v1     | Redfish service root JSON      |
| Frontend     | http://localhost:5173                | placeholder page               |
| Postgres     | `psql -h localhost -U fleetops fleetops` | tables + enums from migration 0001 |

Backend only, without Docker (needs a reachable Postgres):

```bash
cd backend
DATABASE_URL="postgres://fleetops:fleetops@localhost:5432/fleetops?sslmode=disable" go run ./cmd/server
```

## Manual test checklist (Phase 1)

1. `docker compose up --build` — all four services start; backend logs
   `connected to database` then `applied migration version=0001_init.sql`.
2. `curl localhost:8080/healthz` → `{"status":"ok"}` (200).
3. `curl localhost:8000/redfish/v1/Systems` → the mock lists its systems.
4. `psql -h localhost -U fleetops fleetops -c '\dt'` → `nodes`, `tickets`,
   `event_logs`, `technicians`, `schema_migrations`.
5. Restart the backend (`docker compose restart backend`) → migration runs
   as a no-op (no duplicate "applied migration" log), healthz still green.
6. `docker compose stop postgres` → healthz returns 503 `unhealthy`;
   `docker compose start postgres` → healthz recovers.

## Phase roadmap

- [x] **Phase 1 — Scaffolding**: compose stack, schema + migration runner,
      health check.
- [ ] **Phase 2 — Redfish adapter + poller**: normalize vendor JSON, background
      sync, event log on state changes.
- [ ] **Phase 3 — REST API**: nodes/tickets/events endpoints, power actions
      forwarded to the mock.
- [ ] **Phase 4 — Frontend**: Vite + React + TS dashboard.
- [ ] **Phase 5 — Observability** (optional): Prometheus metrics + Grafana.
