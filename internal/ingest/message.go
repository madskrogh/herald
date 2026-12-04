package ingest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/madskrogh/herald/internal/eventtype"
	"github.com/madskrogh/herald/internal/ingest/ingestdb"
	"github.com/madskrogh/herald/internal/retention"
)

// idempotencyKeyTTL is how long an Idempotency-Key holds the Message it was
// first sent with. A repeat within it returns that Message; after it, the key
// creates a new one.
const idempotencyKeyTTL = 24 * time.Hour

// NewMessage is a Message a Tenant submits for one of its Applications.
type NewMessage struct {
	TenantID      uuid.UUID
	ApplicationID uuid.UUID
	EventType     eventtype.EventType
	// Payload is the JSON payload exactly as the Tenant submitted it.
	Payload []byte
	// IdempotencyKey is the Tenant's Idempotency-Key for the Message, or
	// empty for none.
	IdempotencyKey string
	// TraceParent is the trace context the Message is accepted under, as a
	// W3C traceparent, or empty for none. The relay continues the trace from
	// it.
	TraceParent string
}

// Message is a single notification a Tenant submitted for one Application,
// with the Deliveries Herald worked out for it.
type Message struct {
	ID            uuid.UUID
	TenantID      uuid.UUID
	ApplicationID uuid.UUID
	EventType     string
	Payload       []byte
	CreatedAt     time.Time
	// HandedOffAt is when the Message's Deliveries were handed off to the
	// dispatchers, or zero while they wait in the outbox or after the Message
	// was parked.
	HandedOffAt time.Time
	// ParkedAt is when the Message was Parked, or zero if it isn't.
	ParkedAt   time.Time
	Deliveries []Delivery
}

// Message returns the Tenant's Message with the given ID, without its
// Deliveries. Another Tenant's Message, and one older than retention at now,
// are reported as ErrNotFound (R-137).
func (s *Store) Message(ctx context.Context, tenantID, id uuid.UUID, now time.Time) (Message, error) {
	row, err := s.q.GetMessage(ctx, ingestdb.GetMessageParams{TenantID: tenantID, ID: id, KeptSince: retention.Cutoff(now)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Message{}, fmt.Errorf("get message %s: %w", id, ErrNotFound)
	}
	if err != nil {
		return Message{}, fmt.Errorf("get message %s: %w", id, err)
	}
	return toShownMessage(row), nil
}

// toShownMessage converts a Message as GetMessage reads it: without its
// park_error, which stays for operators (R-122).
func toShownMessage(row ingestdb.GetMessageRow) Message {
	return Message{
		ID:            row.ID,
		TenantID:      row.TenantID,
		ApplicationID: row.ApplicationID,
		EventType:     row.EventType,
		Payload:       row.Payload,
		CreatedAt:     row.CreatedAt,
		HandedOffAt:   row.HandedOffAt.Time, // Zero when NULL.
		ParkedAt:      row.ParkedAt.Time,    // Zero when NULL.
	}
}

// ListMessages returns up to maxResults of the Messages of the Tenant's
// Application whose IDs come before the ID before, newest first: in
// descending ID order. The Messages come without their payloads (R-125) or
// their Deliveries, and those older than retention at now are left out
// (R-137). Another Tenant's Application is reported as ErrNotFound.
func (s *Store) ListMessages(ctx context.Context, tenantID, applicationID, before uuid.UUID, maxResults int32, now time.Time) ([]Message, error) {
	if _, err := s.Application(ctx, tenantID, applicationID); err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	rows, err := s.q.ListMessages(ctx, ingestdb.ListMessagesParams{
		TenantID:      tenantID,
		ApplicationID: applicationID,
		Before:        before,
		MaxResults:    maxResults,
		KeptSince:     retention.Cutoff(now),
	})
	if err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	messages := make([]Message, len(rows))
	for i, row := range rows {
		messages[i] = Message{
			ID:            row.ID,
			TenantID:      row.TenantID,
			ApplicationID: row.ApplicationID,
			EventType:     row.EventType,
			CreatedAt:     row.CreatedAt,
			HandedOffAt:   row.HandedOffAt.Time, // Zero when NULL.
			ParkedAt:      row.ParkedAt.Time,    // Zero when NULL.
		}
	}
	return messages, nil
}

// Delivery is one Message on its way to one Endpoint.
type Delivery struct {
	ID         uuid.UUID
	EndpointID uuid.UUID
}

// CreateMessage accepts a Message at the time now, and works out its
// Deliveries: one to each Endpoint of the Application whose filter matches the
// Event type. The Message and its Deliveries are written in one transaction,
// waiting in the outbox for the relay.
//
// If one of the Tenant's Messages created less than 24 hours before now holds
// m's Idempotency-Key, CreateMessage writes nothing. It returns that Message
// if m repeats its request, and ErrIdempotencyKeyReused if m differs from it.
// It reports whether it created the Message.
func (s *Store) CreateMessage(ctx context.Context, m NewMessage, now time.Time) (Message, bool, error) {
	var (
		msg     Message
		created bool
	)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		endpointIDs, err := matchingEndpoints(ctx, q, m)
		if err != nil {
			return err
		}
		if m.IdempotencyKey != "" {
			// Keys expire lazily: the Message that holds an expired key keeps
			// it until the key is reused, and gives it up here.
			err := q.ReleaseIdempotencyKey(ctx, ingestdb.ReleaseIdempotencyKeyParams{
				TenantID:       m.TenantID,
				IdempotencyKey: m.IdempotencyKey,
				ExpiredBy:      now.Add(-idempotencyKeyTTL),
			})
			if err != nil {
				return fmt.Errorf("release expired idempotency key: %w", err)
			}
		}
		// Concurrent calls with the same key wait here on the unique index
		// until the first commits; then they insert nothing.
		row, err := q.CreateMessage(ctx, ingestdb.CreateMessageParams{
			TenantID:       m.TenantID,
			ApplicationID:  m.ApplicationID,
			EventType:      m.EventType.String(),
			Payload:        m.Payload,
			IdempotencyKey: m.IdempotencyKey,
			Now:            now,
			HasDeliveries:  len(endpointIDs) > 0,
			Traceparent:    m.TraceParent,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			// No row: the Application isn't the Tenant's, or another Message
			// holds the key.
			notFound := fmt.Errorf("application %s: %w", m.ApplicationID, ErrNotFound)
			if m.IdempotencyKey == "" {
				return notFound
			}
			msg, err = messageByIdempotencyKey(ctx, q, m.TenantID, m.IdempotencyKey)
			if errors.Is(err, pgx.ErrNoRows) {
				return notFound
			}
			if err != nil {
				return err
			}
			if !sameRequest(msg, m) {
				return fmt.Errorf("idempotency key of message %s: %w", msg.ID, ErrIdempotencyKeyReused)
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("insert message: %w", err)
		}
		msg, created = toMessage(row), true
		deliveries, err := q.CreateDeliveries(ctx, ingestdb.CreateDeliveriesParams{
			MessageID:   row.ID,
			EndpointIds: endpointIDs,
		})
		if err != nil {
			return fmt.Errorf("insert deliveries: %w", err)
		}
		msg.Deliveries = toDeliveries(deliveries)
		return nil
	})
	if err != nil {
		return Message{}, false, fmt.Errorf("create message: %w", err)
	}
	return msg, created, nil
}

// messageByIdempotencyKey returns the Tenant's Message that holds key, with its
// Deliveries. If there is none, it returns pgx.ErrNoRows.
func messageByIdempotencyKey(ctx context.Context, q *ingestdb.Queries, tenantID uuid.UUID, key string) (Message, error) {
	row, err := q.GetMessageByIdempotencyKey(ctx, ingestdb.GetMessageByIdempotencyKeyParams{
		TenantID:       tenantID,
		IdempotencyKey: key,
	})
	if err != nil {
		return Message{}, fmt.Errorf("get message by idempotency key: %w", err)
	}
	deliveries, err := q.ListDeliveries(ctx, row.ID)
	if err != nil {
		return Message{}, fmt.Errorf("list deliveries of message %s: %w", row.ID, err)
	}
	msg := toMessage(row)
	msg.Deliveries = toDeliveries(deliveries)
	return msg, nil
}

// sameRequest reports whether m repeats the request that created msg: the
// same Application, Event type and payload. Payloads are compared byte for
// byte, since that is how they are stored and delivered: a payload that is
// the same JSON written differently is another request.
func sameRequest(msg Message, m NewMessage) bool {
	return msg.ApplicationID == m.ApplicationID &&
		msg.EventType == m.EventType.String() &&
		bytes.Equal(msg.Payload, m.Payload)
}

// matchingEndpoints returns the IDs of the Endpoints under m's Application
// whose filters match m's Event type, in ID order.
func matchingEndpoints(ctx context.Context, q *ingestdb.Queries, m NewMessage) ([]uuid.UUID, error) {
	rows, err := q.ListEndpointFilters(ctx, ingestdb.ListEndpointFiltersParams{
		TenantID:      m.TenantID,
		ApplicationID: m.ApplicationID,
	})
	if err != nil {
		return nil, fmt.Errorf("list endpoint filters: %w", err)
	}
	var ids []uuid.UUID
	for _, row := range rows {
		filter, err := eventtype.ParseFilter(row.Filter)
		if err != nil {
			// Filters are validated when an Endpoint is created.
			return nil, fmt.Errorf("endpoint %s: %w", row.ID, err)
		}
		if filter.Matches(m.EventType) {
			ids = append(ids, row.ID)
		}
	}
	return ids, nil
}

func toMessage(row ingestdb.IngestMessage) Message {
	return Message{
		ID:            row.ID,
		TenantID:      row.TenantID,
		ApplicationID: row.ApplicationID,
		EventType:     row.EventType,
		Payload:       row.Payload,
		CreatedAt:     row.CreatedAt,
		HandedOffAt:   row.HandedOffAt.Time, // Zero when NULL.
		ParkedAt:      row.ParkedAt.Time,    // Zero when NULL.
	}
}

// toDeliveries converts the Delivery rows that the queries return.
func toDeliveries[Row ingestdb.CreateDeliveriesRow | ingestdb.ListDeliveriesRow](rows []Row) []Delivery {
	deliveries := make([]Delivery, len(rows))
	for i, row := range rows {
		deliveries[i] = Delivery(row)
	}
	return deliveries
}

// MessageStatus is where a Message is: handed off, Parked, or neither and
// still in the Outbox.
type MessageStatus struct {
	ID uuid.UUID
	// IdempotencyKey is the Tenant's Idempotency-Key, or empty for none.
	IdempotencyKey string
	HandedOff      bool
	Parked         bool
}

// TenantMessages returns where each of the Tenant's Messages is, in ID
// order. Tests use it, to check where HandOff left the Messages; herald-api
// has no use for it.
func (s *Store) TenantMessages(ctx context.Context, tenantID uuid.UUID) ([]MessageStatus, error) {
	rows, err := s.q.ListTenantMessages(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list messages of tenant %s: %w", tenantID, err)
	}
	messages := make([]MessageStatus, len(rows))
	for i, row := range rows {
		messages[i] = MessageStatus(row)
	}
	return messages, nil
}

// UnparkMessage returns the parked Message with the given ID to the outbox, as
// an operator does by clearing its parked_at and park_error (R-60). Tests use
// it in the operator's place; herald-api has no use for it.
func (s *Store) UnparkMessage(ctx context.Context, id uuid.UUID) error {
	if err := s.q.UnparkMessage(ctx, id); err != nil {
		return fmt.Errorf("unpark message %s: %w", id, err)
	}
	return nil
}
