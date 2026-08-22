// Package poller will hold the background sync loop (Phase 2): poll every
// known node's Redfish endpoint on an interval, upsert into the nodes
// table, and write event_logs rows on state changes.
package poller
