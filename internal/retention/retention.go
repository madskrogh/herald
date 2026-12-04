// Package retention deletes each Message, with its Deliveries and their
// Attempts, once it is older than retention (R-18). Each service runs its own
// rounds on its own schema (ADR 0002): herald-api on ingest, and each
// dispatcher on delivery. The stores do the deleting; this package runs the
// rounds, and leaves their spans and log lines (R-138, R-139).
package retention

import (
	"time"
	"uuid"
)

const (
	// Retention is how long Herald keeps a Message, counted from when it was
	// accepted: the spec's `retention`. A Message older than this is gone,
	// whether or not a round has deleted it yet (R-137).
	Retention = 30 * 24 * time.Hour
	// Lag is how long after a Message passes Retention it may take to delete
	// it: the spec's `retention-lag`.
	Lag = 24 * time.Hour
)

// Cutoff returns when a Message must have been accepted to be kept at now:
// one accepted before it is older than Retention.
func Cutoff(now time.Time) time.Time {
	return now.Add(-Retention)
}

// Deleted is what a store deleted in one go.
type Deleted struct {
	Messages   int
	Deliveries int
	// Attempts is always 0 from herald-api, which holds none.
	Attempts int
	// Unsent holds the Messages deleted before they were handed off. Only
	// herald-api holds such Messages.
	Unsent []UnsentMessage
}

// UnsentMessage is a Message deleted while it was in the Outbox or Parked.
type UnsentMessage struct {
	ID            uuid.UUID
	TenantID      uuid.UUID
	ApplicationID uuid.UUID
	Deliveries    int
	// Parked is whether the Message was Parked, rather than in the Outbox.
	Parked bool
	// ParkError is the error a Parked Message was Parked with.
	ParkError string
}
