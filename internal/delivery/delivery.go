// Package delivery owns herald-dispatcher's delivery schema: its migrations,
// the Deliveries stored in it, and the intake that stores the Batches the
// relay in herald-api hands off (ADR 0002).
package delivery

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/madskrogh/herald/internal/delivery/deliverydb"
	"github.com/madskrogh/herald/internal/migrate"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Migrate applies the delivery schema's migrations that haven't been applied
// to the database at databaseURL. It is run as a one-shot step before
// herald-dispatcher starts, never by the service itself.
func Migrate(ctx context.Context, databaseURL string, logger *slog.Logger) error {
	fsys, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return fmt.Errorf("read embedded migrations: %w", err)
	}
	schema := migrate.Schema{Name: "delivery", Create: "CREATE SCHEMA IF NOT EXISTS delivery"}
	return migrate.Run(ctx, databaseURL, schema, fsys, logger)
}

// tracerName names the tracer of the dispatcher's spans.
const tracerName = "github.com/madskrogh/herald/internal/delivery"

// ErrNotFound is returned when a Delivery doesn't exist.
var ErrNotFound = errors.New("not found")

// ErrNotReplayable is returned when a Delivery is pending, so it can't be
// replayed.
var ErrNotReplayable = errors.New("not replayable")

// State is where a Delivery is in its life: pending until an Attempt
// succeeds or the retry schedule runs out.
type State string

// The states of a Delivery.
const (
	// StatePending is the state of a Delivery that is waiting for its next
	// Attempt.
	StatePending State = "pending"
	// StateSucceeded is the state of a Delivery with a successful Attempt.
	StateSucceeded State = "succeeded"
	// StateFailed is the state of a Delivery whose retry schedule ran out.
	StateFailed State = "failed"
)

// Delivery is one Message on its way to one Endpoint.
type Delivery struct {
	ID        uuid.UUID
	MessageID uuid.UUID
	TenantID  uuid.UUID
	// ApplicationID is zero for a Message handed off before Batches carried
	// it.
	ApplicationID uuid.UUID
	EventType     string
	// The JSON payload exactly as the Tenant submitted it.
	Payload  []byte
	Endpoint Endpoint
	State    State
	// When the next Attempt is due. While a worker holds a lease on the
	// Delivery it is when the lease runs out, and once the Delivery has
	// succeeded or failed it is left as it was at the last claim.
	NextAttemptAt time.Time
	// TraceParent is the context of the span that stored the Delivery, as a
	// W3C traceparent, so that every Attempt for it, whenever and wherever it
	// runs, joins the Message's trace. Empty for a Delivery stored before
	// Deliveries kept their trace context.
	TraceParent string
	// Replay is the replay the Delivery is on: 0 for its original schedule.
	// Its Attempts are numbered from 1 within it.
	Replay int
}

// Endpoint is a Delivery's copy of its Endpoint's details, taken when the
// Message was accepted.
type Endpoint struct {
	ID  uuid.UUID
	URL string
	// The signing secrets encrypted with the keyring (internal/keyring), with
	// the Endpoint's ID in canonical text form as associated data.
	SigningSecrets [][]byte
}

// Store reads and writes the delivery schema.
type Store struct {
	pool *pgxpool.Pool
	q    *deliverydb.Queries
}

// NewStore returns a Store that uses pool.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool, q: deliverydb.New(pool)}
}

// insert stores messages and deliveries in one transaction, leaving any that
// are already stored as they are.
func (s *Store) insert(ctx context.Context, messages []deliverydb.InsertMessageParams, deliveries []deliverydb.InsertDeliveryParams) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		var err error
		q.InsertMessage(ctx, messages).Exec(func(i int, e error) {
			if e != nil && err == nil {
				err = fmt.Errorf("insert message %s: %w", messages[i].ID, e)
			}
		})
		if err != nil {
			return err
		}
		q.InsertDelivery(ctx, deliveries).Exec(func(i int, e error) {
			if e != nil && err == nil {
				err = fmt.Errorf("insert delivery %s: %w", deliveries[i].ID, e)
			}
		})
		return err
	})
}

// MessageDeliveries returns the Deliveries of the Message with the given ID,
// ordered by ID. A Message that hasn't been handed off has none. Tests use
// it, to check the Deliveries a dispatcher stored.
func (s *Store) MessageDeliveries(ctx context.Context, messageID uuid.UUID) ([]Delivery, error) {
	rows, err := s.q.ListMessageDeliveries(ctx, messageID)
	if err != nil {
		return nil, fmt.Errorf("list deliveries of message %s: %w", messageID, err)
	}
	var deliveries []Delivery
	for _, row := range rows {
		deliveries = append(deliveries, deliveryFromRow(deliverydb.GetDeliveryRow(row)))
	}
	return deliveries, nil
}

// Delivery returns the Delivery with the given ID.
func (s *Store) Delivery(ctx context.Context, id uuid.UUID) (Delivery, error) {
	row, err := s.q.GetDelivery(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Delivery{}, fmt.Errorf("get delivery %s: %w", id, ErrNotFound)
	}
	if err != nil {
		return Delivery{}, fmt.Errorf("get delivery %s: %w", id, err)
	}
	return deliveryFromRow(row), nil
}

// Replay returns the Tenant's succeeded or failed Delivery to pending, on a
// fresh retry schedule due at now, and returns the number of the replay. Its
// Attempts are signed with signingSecrets, the Endpoint's current ones,
// encrypted as a Delivery's are, and continue the trace of traceParent. Its
// earlier Attempts stay.
//
// It returns an error wrapping ErrNotFound for a Delivery that doesn't exist
// or isn't the Tenant's, and one wrapping ErrNotReplayable for a pending one.
// Of calls at the same moment for one Delivery, one replays it and the others
// find it pending.
func (s *Store) Replay(ctx context.Context, tenantID, deliveryID uuid.UUID, signingSecrets [][]byte, traceParent string, now time.Time) (int, error) {
	replay, err := s.q.ReplayDelivery(ctx, deliverydb.ReplayDeliveryParams{
		Now: now, SigningSecrets: signingSecrets, Traceparent: traceParent, ID: deliveryID, TenantID: tenantID,
	})
	if err == nil {
		return int(replay), nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("replay delivery %s: %w", deliveryID, err)
	}
	found, err := s.q.DeliveryOfTenant(ctx, deliverydb.DeliveryOfTenantParams{DeliveryID: deliveryID, TenantID: tenantID})
	if err != nil {
		return 0, fmt.Errorf("find delivery %s: %w", deliveryID, err)
	}
	if !found {
		return 0, fmt.Errorf("replay delivery %s: %w", deliveryID, ErrNotFound)
	}
	return 0, fmt.Errorf("replay delivery %s: %w", deliveryID, ErrNotReplayable)
}

// applicationIDAttr returns id as a span attribute: empty when it is zero,
// for a Message handed off before Batches carried its Application.
func applicationIDAttr(id uuid.UUID) string {
	if id == (uuid.UUID{}) {
		return ""
	}
	return id.String()
}

// deliveryFromRow returns the Delivery a query read. Every query that reads a
// whole Delivery returns the same columns, so its rows convert to this type.
func deliveryFromRow(row deliverydb.GetDeliveryRow) Delivery {
	return Delivery{
		ID:        row.ID,
		MessageID: row.MessageID,
		TenantID:  row.TenantID,
		// Zero when NULL.
		ApplicationID: uuid.UUID(row.ApplicationID.Bytes),
		EventType:     row.EventType,
		Payload:       row.Payload,
		Endpoint: Endpoint{
			ID:             row.EndpointID,
			URL:            row.EndpointURL,
			SigningSecrets: row.SigningSecrets,
		},
		State:         State(row.State),
		NextAttemptAt: row.NextAttemptAt,
		TraceParent:   row.Traceparent,
		Replay:        int(row.Replay),
	}
}
