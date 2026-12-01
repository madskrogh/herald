// Package deliveryread is how herald-api reads Deliveries and Attempts, which
// only the dispatchers read from the delivery schema (ADR 0002): it asks them
// over NATS request-reply, to their queue group. What a request and its reply
// hold is the protobuf package herald.read.v1 (internal/gen/herald/read/v1).
package deliveryread

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"

	readv1 "github.com/madskrogh/herald/internal/gen/herald/read/v1"
	"github.com/madskrogh/herald/internal/telemetry"
)

// QueueGroup is the queue group every dispatcher subscribes in, so that each
// request goes to one of them.
const QueueGroup = "herald-dispatcher"

// Timeout is how long herald-api waits for an answer, and a dispatcher takes
// to read: `read-timeout` in the spec's limits.
const Timeout = 5 * time.Second

// Subjects are the NATS subjects the requests are sent to.
type Subjects struct {
	// Deliveries is where a Message's Deliveries are asked for.
	Deliveries string
	// Attempts is where a Delivery's Attempts are asked for.
	Attempts string
}

// DefaultSubjects are the subjects herald-api and herald-dispatcher use.
var DefaultSubjects = Subjects{
	Deliveries: "herald.read.v1.deliveries",
	Attempts:   "herald.read.v1.attempts",
}

// ErrUnavailable is returned when no dispatcher answered in time, or one
// answered that it couldn't read.
var ErrUnavailable = errors.New("dispatchers unavailable")

// ErrNotFound is returned when a Delivery doesn't exist, or isn't one of the
// Tenant's.
var ErrNotFound = errors.New("not found")

// Client asks the dispatchers for Deliveries and Attempts.
type Client struct {
	nc       *nats.Conn
	subjects Subjects
}

// NewClient returns a Client that sends its requests over nc, to subjects.
func NewClient(nc *nats.Conn, subjects Subjects) *Client {
	return &Client{nc: nc, subjects: subjects}
}

// Deliveries returns up to limit Deliveries of the Tenant's Message, in
// ascending ID order, those with an ID after the Delivery after (the nil UUID
// for the first page). The request carries the trace context in ctx.
func (c *Client) Deliveries(ctx context.Context, tenantID, messageID, after uuid.UUID, limit int32) ([]*readv1.Delivery, error) {
	reply := &readv1.ListDeliveriesReply{}
	req := &readv1.ListDeliveriesRequest{TenantId: tenantID.String(), MessageId: messageID.String(), After: after.String(), Limit: limit}
	if err := c.request(ctx, c.subjects.Deliveries, req, reply); err != nil {
		return nil, err
	}
	if !reply.GetRead() {
		return nil, fmt.Errorf("%w: %s", ErrUnavailable, reply.GetError())
	}
	return reply.GetDeliveries(), nil
}

// Attempts returns up to limit Attempts of the Tenant's Delivery, oldest
// first, starting at the Attempt with the replay and number given (0 and 0
// for the first page). It returns ErrNotFound when the Delivery doesn't exist
// or isn't the Tenant's.
func (c *Client) Attempts(ctx context.Context, tenantID, deliveryID uuid.UUID, fromReplay, fromNumber, limit int32) ([]*readv1.Attempt, error) {
	reply := &readv1.ListAttemptsReply{}
	req := &readv1.ListAttemptsRequest{TenantId: tenantID.String(), DeliveryId: deliveryID.String(), FromReplay: fromReplay, FromNumber: fromNumber, Limit: limit}
	if err := c.request(ctx, c.subjects.Attempts, req, reply); err != nil {
		return nil, err
	}
	switch {
	case reply.GetNotFound():
		return nil, ErrNotFound
	case !reply.GetRead():
		return nil, fmt.Errorf("%w: %s", ErrUnavailable, reply.GetError())
	}
	return reply.GetAttempts(), nil
}

// request sends req to subject, within Timeout, with the trace context in ctx
// as its traceparent header, and decodes the reply into reply.
func (c *Client) request(ctx context.Context, subject string, req, reply proto.Message) error {
	data, err := proto.Marshal(req)
	if err != nil {
		return fmt.Errorf("encode request: %w", err)
	}
	msg := nats.NewMsg(subject)
	msg.Data = data
	if tp := telemetry.TraceParent(ctx); tp != "" {
		msg.Header.Set(TraceParentHeader, tp)
	}
	callCtx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	resp, err := c.nc.RequestMsgWithContext(callCtx, msg)
	if err != nil {
		// A call the caller cancelled is its own. Otherwise there were no
		// responders, or none answered in time.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if err := proto.Unmarshal(resp.Data, reply); err != nil {
		return fmt.Errorf("%w: decode reply: %w", ErrUnavailable, err)
	}
	return nil
}

// TraceParentHeader is the NATS header that carries the trace context of the
// Tenant API call a request is made for.
const TraceParentHeader = "traceparent"
