package delivery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/nats-io/nats.go"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/protobuf/proto"

	"github.com/madskrogh/herald/internal/deliveryread"
	replayv1 "github.com/madskrogh/herald/internal/gen/herald/replay/v1"
	"github.com/madskrogh/herald/internal/telemetry"
)

// Replayer answers herald-api's requests to replay a Delivery, which it asks
// of the dispatchers because only they write the delivery schema (ADR 0002).
type Replayer struct {
	store  *Store
	now    func() time.Time
	tracer trace.Tracer
	logger *slog.Logger
}

// NewReplayer returns a Replayer that replays Deliveries in store, with
// retry schedules due at now's time, and whose spans tp makes.
func NewReplayer(store *Store, now func() time.Time, tp trace.TracerProvider, logger *slog.Logger) *Replayer {
	if tp == nil {
		tp = noop.NewTracerProvider()
	}
	return &Replayer{store: store, now: now, tracer: tp.Tracer(tracerName), logger: logger}
}

// Subscribe subscribes the replayer to the requests sent to subject, in queue
// group queue, and returns the subscription once the NATS server has it.
//
// As for the Reader, requests are handled with ctx's values but not its
// cancellation: the ones already received are answered when shutdown drains
// the connection.
func (r *Replayer) Subscribe(ctx context.Context, nc *nats.Conn, subject, queue string) (*nats.Subscription, error) {
	ctx = context.WithoutCancel(ctx)
	sub, err := nc.QueueSubscribe(subject, queue, func(m *nats.Msg) { r.answer(ctx, m) })
	if err != nil {
		return nil, fmt.Errorf("subscribe to %s: %w", subject, err)
	}
	if err := nc.Flush(); err != nil {
		_ = sub.Unsubscribe()
		return nil, fmt.Errorf("flush subscription to %s: %w", subject, err)
	}
	return sub, nil
}

// answer handles the request in m and replies with what replay returns.
func (r *Replayer) answer(ctx context.Context, m *nats.Msg) {
	ctx, cancel := context.WithTimeout(ctx, deliveryread.Timeout)
	defer cancel()
	data, err := proto.Marshal(r.replay(ctx, m))
	if err != nil {
		r.logger.ErrorContext(ctx, "encode replay reply", "error", err)
		return
	}
	if err := m.Respond(data); err != nil {
		r.logger.ErrorContext(ctx, "send replay reply", "error", err)
	}
}

// replay replays the Delivery a ReplayDeliveryRequest names. A request that
// doesn't decode, names an ID that isn't a UUID or carries no signing secret
// is answered as not replayed, without a span: herald-api sends only valid
// requests, so it is a bug on its side.
//
// The replay's span is a child of the call's, linked to the span the Message
// was accepted under, and its context is the one the replay's Attempts
// continue.
func (r *Replayer) replay(ctx context.Context, m *nats.Msg) *replayv1.ReplayDeliveryReply {
	req := &replayv1.ReplayDeliveryRequest{}
	if err := proto.Unmarshal(m.Data, req); err != nil {
		return &replayv1.ReplayDeliveryReply{Error: fmt.Sprintf("decode request: %v", err)}
	}
	tenantID, deliveryID, _, err := parseIDs(req.GetTenantId(), req.GetDeliveryId(), "")
	if err != nil {
		return &replayv1.ReplayDeliveryReply{Error: err.Error()}
	}
	if len(req.GetSigningSecrets()) == 0 {
		return &replayv1.ReplayDeliveryReply{Error: "no signing secrets"}
	}
	var opts []trace.SpanStartOption
	if link, ok := telemetry.Link(req.GetMessageTraceparent()); ok {
		opts = append(opts, trace.WithLinks(link))
	}
	opts = append(opts,
		trace.WithSpanKind(trace.SpanKindServer),
		trace.WithAttributes(
			telemetry.TenantID.String(tenantID.String()),
			telemetry.DeliveryID.String(deliveryID.String()),
			telemetry.Replay.Int(0),
		))
	ctx, span := telemetry.Start(ctx, r.tracer, m.Header.Get(deliveryread.TraceParentHeader), telemetry.SpanReplayDelivery, opts...)
	replay, err := r.store.Replay(ctx, tenantID, deliveryID, req.GetSigningSecrets(), telemetry.TraceParent(ctx), r.now())
	switch {
	case err == nil:
		span.SetAttributes(telemetry.Replay.Int(replay))
		telemetry.End(span, telemetry.OutcomeReplayed, nil)
		return &replayv1.ReplayDeliveryReply{Replayed: true, Replay: int32(replay)}
	case errors.Is(err, ErrNotFound):
		telemetry.End(span, telemetry.OutcomeNotFound, nil)
		return &replayv1.ReplayDeliveryReply{NotFound: true}
	case errors.Is(err, ErrNotReplayable):
		telemetry.End(span, telemetry.OutcomeNotReplayable, nil)
		return &replayv1.ReplayDeliveryReply{NotReplayable: true}
	}
	telemetry.End(span, telemetry.OutcomeFailed, err)
	return &replayv1.ReplayDeliveryReply{Error: err.Error()}
}
