// Package models defines the internal domain types shared by the store,
// API, and poller.
//
// WHY THIS PACKAGE EXISTS: these structs are *our* clean, flat shapes —
// the whole point of the project. Redfish's JSON is verbose and deeply
// nested; the adapter (Phase 2) translates it into these types once, at
// the boundary, so no other code ever needs to know what Redfish looks
// like. The struct json tags define the REST API wire format too, so the
// frontend's types.ts mirrors exactly what you see here.
//
// WHY STRING-TYPED ENUMS: Go has no native enum. The idiom is a named
// string type + typed constants. The compiler then stops you from passing
// a random string where a HealthStatus belongs, values read nicely in
// JSON/logs/DB ("critical", not 2), and they match the Postgres enum
// labels 1:1 so they round-trip through the DB without mapping tables.
package models

import "time"

// PowerState mirrors the power_state Postgres enum: is the machine on?
type PowerState string

// The allowed PowerState values. "unknown" exists because a node we can't
// reach still needs SOME honest value — never guess hardware state.
const (
	PowerOn      PowerState = "on"
	PowerOff     PowerState = "off"
	PowerUnknown PowerState = "unknown"
)

// HealthStatus mirrors the health_status Postgres enum: Redfish's
// Status.Health (OK/Warning/Critical) normalized to lowercase.
type HealthStatus string

const (
	HealthOK       HealthStatus = "ok"
	HealthWarning  HealthStatus = "warning"
	HealthCritical HealthStatus = "critical"
	HealthUnknown  HealthStatus = "unknown"
)

// Node is one physical (simulated) server, kept in sync from the Redfish
// mock by the poller.
//
// WHY POINTER FIELDS (*string, *time.Time): they model NULLable DB columns.
// A nil pointer marshals to JSON null, which is more honest than an empty
// string ("no model recorded" vs "model is ”").
type Node struct {
	ID              string       `json:"id"`               // our internal UUID (primary key)
	RedfishID       string       `json:"redfish_id"`       // the vendor's Id for this system
	Hostname        string       `json:"hostname"`         // human-friendly name
	RedfishEndpoint string       `json:"redfish_endpoint"` // base URL the poller fetches from
	Datacenter      string       `json:"datacenter"`       // e.g. "us-east-1"
	Rack            string       `json:"rack"`             // e.g. "R42"
	Slot            int          `json:"slot"`             // position in the rack
	PowerState      PowerState   `json:"power_state"`      // from Redfish PowerState
	Health          HealthStatus `json:"health"`           // from Redfish Status.Health
	Model           *string      `json:"model"`            // e.g. "PowerEdge R750"; cosmetic
	LastSyncedAt    *time.Time   `json:"last_synced_at"`   // last SUCCESSFUL poll; nil = never synced
	SyncError       *string      `json:"sync_error"`       // last poll error; nil = last poll was fine
	CreatedAt       time.Time    `json:"created_at"`       // row bookkeeping
	UpdatedAt       time.Time    `json:"updated_at"`
}

// TicketType mirrors the ticket_type Postgres enum: what kind of work.
type TicketType string

const (
	TicketRepair       TicketType = "repair"       // fix something broken
	TicketRMA          TicketType = "rma"          // return faulty hardware to vendor
	TicketProvisioning TicketType = "provisioning" // bring a new node into service
	TicketInspection   TicketType = "inspection"   // go look at it
)

// TicketStatus mirrors the ticket_status Postgres enum: workflow position.
type TicketStatus string

const (
	TicketOpen       TicketStatus = "open"
	TicketInProgress TicketStatus = "in_progress"
	TicketResolved   TicketStatus = "resolved" // work done, awaiting confirmation
	TicketClosed     TicketStatus = "closed"   // confirmed and finished
)

// TicketPriority mirrors the ticket_priority Postgres enum.
type TicketPriority string

const (
	PriorityLow    TicketPriority = "low"
	PriorityMedium TicketPriority = "medium"
	PriorityHigh   TicketPriority = "high"
	PriorityUrgent TicketPriority = "urgent"
)

// Ticket is a repair/provisioning/RMA workflow item against one Node.
type Ticket struct {
	ID                   string         `json:"id"`
	NodeID               string         `json:"node_id"` // FK -> Node.ID
	Type                 TicketType     `json:"type"`
	Status               TicketStatus   `json:"status"`
	Priority             TicketPriority `json:"priority"`
	Title                string         `json:"title"`
	Description          *string        `json:"description"`            // nullable free text
	AssignedTechnicianID *string        `json:"assigned_technician_id"` // nil = unassigned
	CreatedAt            time.Time      `json:"created_at"`
	ResolvedAt           *time.Time     `json:"resolved_at"` // set when status moves to resolved
}

// EventType mirrors the event_type Postgres enum: what kind of history row.
type EventType string

const (
	EventStateChange         EventType = "state_change"          // poller saw health/power flip
	EventSyncError           EventType = "sync_error"            // poller couldn't reach the node
	EventPowerAction         EventType = "power_action"          // someone pressed reboot/on/off via our API
	EventTicketCreated       EventType = "ticket_created"        // a ticket was opened on this node
	EventTicketStatusChanged EventType = "ticket_status_changed" // a ticket moved through the workflow
)

// EventLog is one row of a node's append-only history — the "what happened
// to this machine and when" audit trail shown on the node detail page.
type EventLog struct {
	ID        string    `json:"id"`
	NodeID    string    `json:"node_id"`
	EventType EventType `json:"event_type"`
	Message   string    `json:"message"` // human-readable, e.g. "health changed ok -> warning"
	// Raw JSON passed through untouched (JSONB column). []byte instead of a
	// struct because metadata is deliberately free-form — different event
	// types stash different context (old/new values, actor, ...).
	Metadata  []byte    `json:"metadata,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Technician is someone tickets can be assigned to.
type Technician struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Email  string `json:"email"`
	Active bool   `json:"active"` // false = left the team; keep the row for old tickets' sake
}
