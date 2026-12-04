package ingest

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/madskrogh/herald/internal/ingest/ingestdb"
	"github.com/madskrogh/herald/internal/retention"
)

// ReplayableDelivery is a Delivery with what a replay needs of the Message it
// is for and of its Endpoint.
type ReplayableDelivery struct {
	ID         uuid.UUID
	MessageID  uuid.UUID
	EndpointID uuid.UUID
	// MessageAcceptedAt is when the Message was accepted, which retention
	// counts from.
	MessageAcceptedAt time.Time
	// MessageTraceParent is the trace context the Message was accepted
	// under, as a W3C traceparent, or empty if it was stored without one.
	MessageTraceParent string
	// SigningSecrets are the Endpoint's current signing secrets, encrypted
	// with the keyring, oldest first.
	SigningSecrets [][]byte
}

// DeliveryForReplay returns the Tenant's Delivery with what a replay needs.
// Another Tenant's Delivery, and one whose Message is older than retention at
// now, are reported as ErrNotFound (R-137).
func (s *Store) DeliveryForReplay(ctx context.Context, tenantID, id uuid.UUID, now time.Time) (ReplayableDelivery, error) {
	row, err := s.q.GetDeliveryForReplay(ctx, ingestdb.GetDeliveryForReplayParams{TenantID: tenantID, ID: id, KeptSince: retention.Cutoff(now)})
	if errors.Is(err, pgx.ErrNoRows) {
		return ReplayableDelivery{}, fmt.Errorf("get delivery %s: %w", id, ErrNotFound)
	}
	if err != nil {
		return ReplayableDelivery{}, fmt.Errorf("get delivery %s: %w", id, err)
	}
	return ReplayableDelivery{
		ID:                 row.ID,
		MessageID:          row.MessageID,
		EndpointID:         row.EndpointID,
		MessageAcceptedAt:  row.MessageCreatedAt,
		MessageTraceParent: row.MessageTraceparent,
		SigningSecrets:     row.SigningSecrets,
	}, nil
}

// DeliveryOfTenant returns nil if the Delivery exists and is the Tenant's.
// Another Tenant's Delivery, and one whose Message is older than retention at
// now, are reported as ErrNotFound (R-137).
func (s *Store) DeliveryOfTenant(ctx context.Context, tenantID, id uuid.UUID, now time.Time) error {
	found, err := s.q.DeliveryOfTenant(ctx, ingestdb.DeliveryOfTenantParams{TenantID: tenantID, ID: id, KeptSince: retention.Cutoff(now)})
	if err != nil {
		return fmt.Errorf("find delivery %s: %w", id, err)
	}
	if !found {
		return fmt.Errorf("find delivery %s: %w", id, ErrNotFound)
	}
	return nil
}
