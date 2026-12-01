package delivery

import (
	"context"
	"fmt"
	"log/slog"
	"uuid"

	"github.com/nats-io/nats.go"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/madskrogh/herald/internal/delivery/deliverydb"
	"github.com/madskrogh/herald/internal/deliveryread"
	readv1 "github.com/madskrogh/herald/internal/gen/herald/read/v1"
	"github.com/madskrogh/herald/internal/telemetry"
)

// Reader answers herald-api's requests for Deliveries and Attempts, which it
// asks of the dispatchers because only they read the delivery schema (ADR
// 0002).
type Reader struct {
	store  *Store
	tracer trace.Tracer
	logger *slog.Logger
}

// NewReader returns a Reader that reads from store, and whose spans tp makes.
func NewReader(store *Store, tp trace.TracerProvider, logger *slog.Logger) *Reader {
	if tp == nil {
		tp = noop.NewTracerProvider()
	}
	return &Reader{store: store, tracer: tp.Tracer(tracerName), logger: logger}
}

// Subscribe subscribes the reader to the requests sent to subjects, in queue
// group queue, and returns the subscriptions once the NATS server has them.
//
// Requests are handled with ctx's values but not its cancellation, as the
// intake's Batches are: the ones already received are answered when shutdown
// drains the connection.
func (r *Reader) Subscribe(ctx context.Context, nc *nats.Conn, subjects deliveryread.Subjects, queue string) ([]*nats.Subscription, error) {
	ctx = context.WithoutCancel(ctx)
	var subs []*nats.Subscription
	unsubscribe := func() {
		for _, sub := range subs {
			_ = sub.Unsubscribe()
		}
	}
	handlers := []struct {
		subject string
		handle  func(context.Context, *nats.Msg) (proto.Message, error)
	}{
		{subjects.Deliveries, r.listDeliveries},
		{subjects.Attempts, r.listAttempts},
	}
	for _, h := range handlers {
		sub, err := nc.QueueSubscribe(h.subject, queue, func(m *nats.Msg) { r.answer(ctx, m, h.handle) })
		if err != nil {
			unsubscribe()
			return nil, fmt.Errorf("subscribe to %s: %w", h.subject, err)
		}
		subs = append(subs, sub)
	}
	if err := nc.Flush(); err != nil {
		unsubscribe()
		return nil, fmt.Errorf("flush subscriptions to %s and %s: %w", subjects.Deliveries, subjects.Attempts, err)
	}
	return subs, nil
}

// answer handles the request in m and replies with what handle returns.
func (r *Reader) answer(ctx context.Context, m *nats.Msg, handle func(context.Context, *nats.Msg) (proto.Message, error)) {
	ctx, cancel := context.WithTimeout(ctx, deliveryread.Timeout)
	defer cancel()
	reply, err := handle(ctx, m)
	if err != nil {
		r.logger.WarnContext(ctx, "read request not answered", "subject", m.Subject, "error", err)
		return
	}
	data, err := proto.Marshal(reply)
	if err != nil {
		r.logger.ErrorContext(ctx, "encode read reply", "error", err)
		return
	}
	if err := m.Respond(data); err != nil {
		r.logger.ErrorContext(ctx, "send read reply", "error", err)
	}
}

// maxReadLimit is the most results a request may ask for, so that no request
// reads without bound. herald-api asks for one more than the Tenant API's
// largest page, 101; twice that keeps a reply of Attempts, each with up to
// `response-body-kept` of response body, under NATS' 1 MB maximum message
// size.
const maxReadLimit = 202

// listDeliveries reads the Deliveries a ListDeliveriesRequest asks for. A
// request that doesn't decode, has a limit out of range or an ID that isn't a
// UUID is answered as not read, without a span: herald-api sends only valid
// requests, so it is a bug on its side. The error return is for a reply that
// can't be made, which is left unanswered.
func (r *Reader) listDeliveries(ctx context.Context, m *nats.Msg) (proto.Message, error) {
	req := &readv1.ListDeliveriesRequest{}
	if err := proto.Unmarshal(m.Data, req); err != nil {
		return &readv1.ListDeliveriesReply{Error: fmt.Sprintf("decode request: %v", err)}, nil
	}
	if req.GetLimit() < 1 || req.GetLimit() > maxReadLimit {
		return &readv1.ListDeliveriesReply{Error: fmt.Sprintf("limit %d is not from 1 to %d", req.GetLimit(), maxReadLimit)}, nil
	}
	tenantID, messageID, after, err := parseIDs(req.GetTenantId(), req.GetMessageId(), req.GetAfter())
	if err != nil {
		return &readv1.ListDeliveriesReply{Error: err.Error()}, nil
	}
	ctx, span := telemetry.Start(ctx, r.tracer, m.Header.Get(deliveryread.TraceParentHeader), telemetry.SpanReadDeliveries,
		trace.WithSpanKind(trace.SpanKindServer),
		trace.WithAttributes(telemetry.TenantID.String(tenantID.String()), telemetry.MessageID.String(messageID.String())),
	)
	rows, err := r.store.q.ListMessageDeliveriesPage(ctx, deliverydb.ListMessageDeliveriesPageParams{
		MessageID: messageID, TenantID: tenantID, After: after, MaxResults: req.GetLimit(),
	})
	if err != nil {
		err = fmt.Errorf("list deliveries of message %s: %w", messageID, err)
		telemetry.End(span, telemetry.OutcomeFailed, err)
		return &readv1.ListDeliveriesReply{Error: err.Error()}, nil
	}
	reply := &readv1.ListDeliveriesReply{Read: true}
	for _, row := range rows {
		reply.Deliveries = append(reply.Deliveries, &readv1.Delivery{
			Id: row.ID.String(), MessageId: row.MessageID.String(), EndpointId: row.EndpointID.String(), State: row.State,
		})
	}
	telemetry.End(span, telemetry.OutcomeRead, nil)
	return reply, nil
}

// listAttempts reads the Attempts a ListAttemptsRequest asks for.
func (r *Reader) listAttempts(ctx context.Context, m *nats.Msg) (proto.Message, error) {
	req := &readv1.ListAttemptsRequest{}
	if err := proto.Unmarshal(m.Data, req); err != nil {
		return &readv1.ListAttemptsReply{Error: fmt.Sprintf("decode request: %v", err)}, nil
	}
	if req.GetLimit() < 1 || req.GetLimit() > maxReadLimit {
		return &readv1.ListAttemptsReply{Error: fmt.Sprintf("limit %d is not from 1 to %d", req.GetLimit(), maxReadLimit)}, nil
	}
	tenantID, deliveryID, _, err := parseIDs(req.GetTenantId(), req.GetDeliveryId(), "")
	if err != nil {
		return &readv1.ListAttemptsReply{Error: err.Error()}, nil
	}
	ctx, span := telemetry.Start(ctx, r.tracer, m.Header.Get(deliveryread.TraceParentHeader), telemetry.SpanReadAttempts,
		trace.WithSpanKind(trace.SpanKindServer),
		trace.WithAttributes(telemetry.TenantID.String(tenantID.String()), telemetry.DeliveryID.String(deliveryID.String())),
	)
	reply, outcome, err := r.readAttempts(ctx, tenantID, deliveryID, req)
	if err != nil {
		reply = &readv1.ListAttemptsReply{Error: err.Error()}
	}
	telemetry.End(span, outcome, err)
	return reply, nil
}

// readAttempts reads the Attempts of the Tenant's Delivery. Replay doesn't
// exist yet, so every Attempt is of replay 0, and a page that starts in a
// later replay holds none.
func (r *Reader) readAttempts(ctx context.Context, tenantID, deliveryID uuid.UUID, req *readv1.ListAttemptsRequest) (*readv1.ListAttemptsReply, string, error) {
	found, err := r.store.q.DeliveryOfTenant(ctx, deliverydb.DeliveryOfTenantParams{DeliveryID: deliveryID, TenantID: tenantID})
	if err != nil {
		return nil, telemetry.OutcomeFailed, fmt.Errorf("find delivery %s: %w", deliveryID, err)
	}
	if !found {
		return &readv1.ListAttemptsReply{NotFound: true}, telemetry.OutcomeNotFound, nil
	}
	reply := &readv1.ListAttemptsReply{Read: true}
	if req.GetFromReplay() > 0 {
		return reply, telemetry.OutcomeRead, nil
	}
	rows, err := r.store.q.ListAttemptsPage(ctx, deliverydb.ListAttemptsPageParams{
		DeliveryID: deliveryID, FromNumber: req.GetFromNumber(), MaxResults: req.GetLimit(),
	})
	if err != nil {
		return nil, telemetry.OutcomeFailed, fmt.Errorf("list attempts of delivery %s: %w", deliveryID, err)
	}
	for _, row := range rows {
		reply.Attempts = append(reply.Attempts, &readv1.Attempt{
			Number:       row.Number,
			StartedAt:    timestamppb.New(row.StartedAt),
			StatusCode:   row.StatusCode.Int32,
			LatencyMs:    int64(row.LatencyMs),
			ResponseBody: row.ResponseBody,
			Error:        row.Error.String,
		})
	}
	return reply, telemetry.OutcomeRead, nil
}

// parseIDs parses a request's Tenant ID and its subject's ID, and its
// position's ID if it has one: empty is the nil UUID.
func parseIDs(tenant, subject, position string) (tenantID, subjectID, positionID uuid.UUID, err error) {
	if tenantID, err = uuid.Parse(tenant); err != nil {
		return uuid.UUID{}, uuid.UUID{}, uuid.UUID{}, fmt.Errorf("tenant ID %q: %w", tenant, err)
	}
	if subjectID, err = uuid.Parse(subject); err != nil {
		return uuid.UUID{}, uuid.UUID{}, uuid.UUID{}, fmt.Errorf("ID %q: %w", subject, err)
	}
	if position != "" {
		if positionID, err = uuid.Parse(position); err != nil {
			return uuid.UUID{}, uuid.UUID{}, uuid.UUID{}, fmt.Errorf("position %q: %w", position, err)
		}
	}
	return tenantID, subjectID, positionID, nil
}
