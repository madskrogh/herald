package retention

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/madskrogh/herald/internal/telemetry"
)

// Defaults for the Config fields left zero.
const (
	// defaultMaxMessages bounds how many Messages one transaction deletes,
	// and so how long it holds their rows.
	defaultMaxMessages = 1000
)

// interval is how long Run waits between the starts of rounds: the spec's
// `retention-interval`.
const interval = time.Hour

// tracerName names the tracer of the rounds' spans.
const tracerName = "github.com/madskrogh/herald/internal/retention"

// Store deletes the Messages older than retention from one service's schema.
type Store interface {
	// DeleteMessagesOlderThanRetention deletes up to limit of the Messages
	// older than retention at now, with what they hold, in one transaction.
	DeleteMessagesOlderThanRetention(ctx context.Context, now time.Time, limit int) (Deleted, error)
}

// Config configures Rounds.
type Config struct {
	// TracerProvider makes the spans of each round, or nil for none.
	TracerProvider trace.TracerProvider
	// MaxMessages is the most Messages one transaction deletes, or zero for
	// the default. A round goes on until it deletes fewer. Tests set it, to
	// make a round take several.
	MaxMessages int
}

// Rounds runs the rounds that delete the Messages older than retention from
// one service's schema.
type Rounds struct {
	store  Store
	cfg    Config
	tracer trace.Tracer
	logger *slog.Logger
	// span names the span of each round, and attempts says whether it
	// counts Attempts.
	span     string
	attempts bool
}

// NewIngestRounds returns herald-api's Rounds, which delete from the
// ingest schema through store.
func NewIngestRounds(store Store, cfg Config, logger *slog.Logger) *Rounds {
	return newRounds(store, cfg, logger, telemetry.SpanRetentionIngest, false)
}

// NewDeliveryRounds returns a dispatcher's Rounds, which delete from the
// delivery schema through store.
func NewDeliveryRounds(store Store, cfg Config, logger *slog.Logger) *Rounds {
	return newRounds(store, cfg, logger, telemetry.SpanRetentionDelivery, true)
}

func newRounds(store Store, cfg Config, logger *slog.Logger, span string, attempts bool) *Rounds {
	if cfg.MaxMessages == 0 {
		cfg.MaxMessages = defaultMaxMessages
	}
	if cfg.TracerProvider == nil {
		cfg.TracerProvider = noop.NewTracerProvider()
	}
	return &Rounds{
		store:    store,
		cfg:      cfg,
		tracer:   cfg.TracerProvider.Tracer(tracerName),
		logger:   logger,
		span:     span,
		attempts: attempts,
	}
}

// Run runs a round at once, and then one every interval from the start of
// the one before, until ctx is cancelled. A round that fails, shutdown
// included, is logged, and the next one tries again.
func (r *Rounds) Run(ctx context.Context) {
	for {
		start := time.Now()
		_, err := r.RunOnce(ctx, start)
		wait := max(0, interval-time.Since(start))
		if err != nil {
			r.logger.WarnContext(ctx, "retention round failed", "error", err, "retry_in", wait)
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// RunOnce runs one round at the time now: it deletes every Message older
// than retention at now, MaxMessages at a time, and returns what it deleted.
// Each Message it deleted before it was handed off gets a span and a log
// line (R-139). On an error, what it returns is what it deleted before.
func (r *Rounds) RunOnce(ctx context.Context, now time.Time) (Deleted, error) {
	ctx, span := r.tracer.Start(ctx, r.span, trace.WithNewRoot())
	var total Deleted
	var err error
	for {
		var d Deleted
		d, err = r.store.DeleteMessagesOlderThanRetention(ctx, now, r.cfg.MaxMessages)
		if err != nil {
			break
		}
		total.Messages += d.Messages
		total.Deliveries += d.Deliveries
		total.Attempts += d.Attempts
		total.Unsent = append(total.Unsent, d.Unsent...)
		for _, m := range d.Unsent {
			r.unsent(ctx, m)
		}
		if d.Messages < r.cfg.MaxMessages {
			break
		}
	}
	attrs := []attribute.KeyValue{
		telemetry.DeletedMessages.Int(total.Messages),
		telemetry.DeletedDeliveries.Int(total.Deliveries),
	}
	if r.attempts {
		attrs = append(attrs, telemetry.DeletedAttempts.Int(total.Attempts))
	}
	span.SetAttributes(attrs...)
	outcome := telemetry.OutcomeDeleted
	if err != nil {
		outcome = telemetry.OutcomeFailed
	}
	telemetry.End(span, outcome, err)
	return total, err
}

// unsent leaves the span and the log line of m, which the round deleted
// before it was handed off.
func (r *Rounds) unsent(ctx context.Context, m UnsentMessage) {
	outcome := telemetry.OutcomeDeletedInOutbox
	var err error
	if m.Parked {
		outcome = telemetry.OutcomeDeletedParked
	}
	// The error it was Parked with, which says why it was never delivered.
	// The span records it as an error (R-75), so only when there is one.
	if m.Parked && m.ParkError != "" {
		err = errors.New(m.ParkError)
	}
	ctx, span := r.tracer.Start(ctx, telemetry.SpanRetentionUnsentMessage, trace.WithAttributes(
		telemetry.TenantID.String(m.TenantID.String()),
		telemetry.ApplicationID.String(m.ApplicationID.String()),
		telemetry.MessageID.String(m.ID.String()),
		telemetry.DeliveryCount.Int(m.Deliveries),
	))
	args := []any{"message_id", m.ID, "tenant_id", m.TenantID, "outcome", outcome}
	if m.Parked {
		args = append(args, "error", m.ParkError)
	}
	r.logger.WarnContext(ctx, "message deleted before handoff", args...)
	telemetry.End(span, outcome, err)
}
