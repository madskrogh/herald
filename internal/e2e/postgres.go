package e2e

import (
	"slices"
	"uuid"
)

// The harness reads Herald's Postgres only through the columns in the column
// list (spec/postgres-columns.md), with its own queries (postgres/), never
// through Herald's stores: so it holds any build to the list, not to the
// code's own reading of its tables. Deliveries and Attempts come from the
// Delivery API, not from Postgres.

// DeliveryState is a Delivery's state, as the Delivery API gives it.
type DeliveryState string

// The states of a Delivery (R-13).
const (
	StatePending   DeliveryState = "pending"
	StateSucceeded DeliveryState = "succeeded"
	StateFailed    DeliveryState = "failed"
)

// Delivery is what the harness reads of a Delivery from the Delivery API.
type Delivery struct {
	ID         uuid.UUID
	MessageID  uuid.UUID
	EndpointID uuid.UUID
	State      DeliveryState
}

func anyPending(deliveries []Delivery) bool {
	return slices.ContainsFunc(deliveries, func(d Delivery) bool { return d.State == StatePending })
}
