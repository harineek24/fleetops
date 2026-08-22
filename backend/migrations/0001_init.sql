-- 0001_init.sql — the entire initial FleetOps schema.
--
-- Applied automatically on backend startup by internal/store/migrate.go,
-- inside a transaction (Postgres DDL is transactional, so a failure here
-- leaves the database untouched).
--
-- WHY POSTGRES ENUMS instead of plain TEXT + CHECK constraints: the
-- database itself rejects typos ('criticl' can never be stored), the
-- valid values are documented in the schema, and they map 1:1 onto the
-- typed string constants in internal/models.

-- Is the machine powered? 'unknown' = we couldn't reach it; never guess.
CREATE TYPE power_state AS ENUM ('on', 'off', 'unknown');
-- Redfish Status.Health (OK/Warning/Critical), normalized to lowercase.
CREATE TYPE health_status AS ENUM ('ok', 'warning', 'critical', 'unknown');
-- What kind of work a ticket tracks.
CREATE TYPE ticket_type AS ENUM ('repair', 'rma', 'provisioning', 'inspection');
-- Where a ticket sits in the workflow.
CREATE TYPE ticket_status AS ENUM ('open', 'in_progress', 'resolved', 'closed');
CREATE TYPE ticket_priority AS ENUM ('low', 'medium', 'high', 'urgent');
-- What kind of history row an event_logs entry is.
CREATE TYPE event_type AS ENUM (
  'state_change', 'sync_error', 'power_action',
  'ticket_created', 'ticket_status_changed'
);

-- People that tickets can be assigned to.
CREATE TABLE technicians (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(), -- server-side UUIDs; no app coordination needed
  name TEXT NOT NULL,
  email TEXT NOT NULL UNIQUE,                    -- natural key for a person
  active BOOLEAN NOT NULL DEFAULT true           -- soft-delete: keep rows for old tickets' sake
);

-- One physical (simulated) server, synced from the Redfish mock.
CREATE TABLE nodes (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  redfish_id TEXT NOT NULL,                -- the vendor's Id field for this system
  hostname TEXT NOT NULL,
  redfish_endpoint TEXT NOT NULL UNIQUE,   -- base URL the poller fetches; UNIQUE = one row per endpoint,
                                           -- which is what lets the poller UPSERT by endpoint
  datacenter TEXT NOT NULL,                -- e.g. 'us-east-1'
  rack TEXT NOT NULL,                      -- e.g. 'R42'
  slot INT NOT NULL,                       -- position in the rack
  power_state power_state NOT NULL DEFAULT 'unknown',  -- 'unknown' until first successful poll
  health health_status NOT NULL DEFAULT 'unknown',
  model TEXT,                              -- nullable: cosmetic, e.g. 'PowerEdge R750'
  last_synced_at TIMESTAMPTZ,              -- NULL = never successfully polled
  sync_error TEXT,                         -- last poll's error message; NULL = last poll succeeded
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),  -- TIMESTAMPTZ (with time zone) always, so
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()   -- timestamps are unambiguous UTC instants
);

-- A repair/RMA/provisioning/inspection workflow item against a node.
CREATE TABLE tickets (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE, -- node removed => its tickets go too
  type ticket_type NOT NULL,
  status ticket_status NOT NULL DEFAULT 'open',      -- new tickets start open
  priority ticket_priority NOT NULL DEFAULT 'medium',
  title TEXT NOT NULL,
  description TEXT,                                  -- nullable free text
  assigned_technician_id UUID REFERENCES technicians(id), -- nullable = unassigned;
                                                          -- NO cascade: deleting a technician
                                                          -- must not delete tickets
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  resolved_at TIMESTAMPTZ                            -- set when status moves to resolved
);

-- Append-only history per node: state changes, sync failures, power
-- actions, ticket activity. Never updated, only inserted.
CREATE TABLE event_logs (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  node_id UUID NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  event_type event_type NOT NULL,
  message TEXT NOT NULL,       -- human-readable summary, e.g. 'health changed ok -> warning'
  metadata JSONB,              -- free-form extra context (old/new values, actor, ...);
                               -- JSONB not JSON: stored parsed, so it's queryable/indexable
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Indexes for the query patterns the API will actually have:
CREATE INDEX idx_nodes_health ON nodes(health);            -- dashboard filter ?health=critical
CREATE INDEX idx_nodes_datacenter ON nodes(datacenter);    -- dashboard filter ?datacenter=...
CREATE INDEX idx_tickets_status ON tickets(status);        -- tickets board columns
CREATE INDEX idx_tickets_node_id ON tickets(node_id);      -- "tickets for this node" on detail page
-- Composite, DESC-ordered: "latest events for node X" becomes a pure index
-- walk with no sort step.
CREATE INDEX idx_event_logs_node_id ON event_logs(node_id, created_at DESC);
