// Package deliveryreplay is how herald-api replays a Delivery, which only the
// dispatchers change in the delivery schema (ADR 0002): it asks them over
// NATS request-reply, to their queue group, as deliveryread does for reads.
// What a request and its reply hold is the protobuf package herald.replay.v1
// (internal/gen/herald/replay/v1).
package deliveryreplay

import (
	"context"
	"errors"
	"fmt"
	"uuid"

	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"

	"github.com/madskrogh/herald/internal/deliveryread"
	replayv1 "github.com/madskrogh/herald/internal/gen/herald/replay/v1"
	"github.com/madskrogh/herald/internal/telemetry"
)

// Subject is the NATS subject the requests are sent to.
const Subject = "herald.replay.v1.delivery"

// ErrNotReplayable is returned when the Delivery is pending, so it was left
// as it was.
var ErrNotReplayable = errors.New("not replayable")

// Client asks the dispatchers to replay a Delivery.
type Client struct {
	nc      *nats.Conn
	subject string
}

// NewClient returns a Client that sends its requests over nc, to subject.
func NewClient(nc *nats.Conn, subject string) *Client {
	return &Client{nc: nc, subject: subject}
}

// Replay asks a dispatcher to replay the Tenant's Delivery, signing its
// Attempts with signingSecrets, the Endpoint's current ones as the keyring
// encrypted them. messageTraceParent is the context the Delivery's Message was
// accepted under, which the dispatcher's span links to, or empty. The request
// carries the trace context in ctx. It returns the number of the replay.
//
// It returns an error wrapping deliveryread.ErrNotFound for a Delivery that
// doesn't exist or isn't the Tenant's, ErrNotReplayable for a pending one,
// and deliveryread.ErrUnavailable when no dispatcher answered in time, or one
// couldn't say. Which of them a reply that was lost on its way back was is
// not known: the Delivery may have been replayed.
func (c *Client) Replay(ctx context.Context, tenantID, deliveryID uuid.UUID, signingSecrets [][]byte, messageTraceParent string) (int32, error) {
	req := &replayv1.ReplayDeliveryRequest{
		TenantId: tenantID.String(), DeliveryId: deliveryID.String(),
		SigningSecrets: signingSecrets, MessageTraceparent: messageTraceParent,
	}
	data, err := proto.Marshal(req)
	if err != nil {
		return 0, fmt.Errorf("encode request: %w", err)
	}
	msg := nats.NewMsg(c.subject)
	msg.Data = data
	if tp := telemetry.TraceParent(ctx); tp != "" {
		msg.Header.Set(deliveryread.TraceParentHeader, tp)
	}
	callCtx, cancel := context.WithTimeout(ctx, deliveryread.Timeout)
	defer cancel()
	resp, err := c.nc.RequestMsgWithContext(callCtx, msg)
	if err != nil {
		// A call the caller cancelled is its own. Otherwise there were no
		// responders, or none answered in time.
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, fmt.Errorf("%w: %w", deliveryread.ErrUnavailable, err)
	}
	reply := &replayv1.ReplayDeliveryReply{}
	if err := proto.Unmarshal(resp.Data, reply); err != nil {
		return 0, fmt.Errorf("%w: decode reply: %w", deliveryread.ErrUnavailable, err)
	}
	switch {
	case reply.GetReplayed():
		return reply.GetReplay(), nil
	case reply.GetNotFound():
		return 0, deliveryread.ErrNotFound
	case reply.GetNotReplayable():
		return 0, ErrNotReplayable
	}
	return 0, fmt.Errorf("%w: %s", deliveryread.ErrUnavailable, reply.GetError())
}
