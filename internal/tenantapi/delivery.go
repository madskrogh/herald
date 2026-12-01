package tenantapi

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"strings"
	"uuid"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/madskrogh/herald/internal/deliveryread"
	readv1 "github.com/madskrogh/herald/internal/gen/herald/read/v1"
	tenantv1 "github.com/madskrogh/herald/internal/gen/herald/tenant/v1"
	"github.com/madskrogh/herald/internal/ingest"
)

// DeliveryReader reads Deliveries and Attempts from the dispatchers, which
// are the only readers of the delivery schema (ADR 0002). Its methods return
// an error wrapping deliveryread.ErrUnavailable when no dispatcher answers.
type DeliveryReader interface {
	// Deliveries returns up to limit of the Tenant's Message's Deliveries
	// after the one with ID after, in ascending ID order.
	Deliveries(ctx context.Context, tenantID, messageID, after uuid.UUID, limit int32) ([]*readv1.Delivery, error)
	// Attempts returns up to limit of the Tenant's Delivery's Attempts, from
	// the one with the replay and number given. It returns an error
	// wrapping deliveryread.ErrNotFound for a Delivery that doesn't exist or
	// isn't the Tenant's.
	Attempts(ctx context.Context, tenantID, deliveryID uuid.UUID, fromReplay, fromNumber, limit int32) ([]*readv1.Attempt, error)
}

// deliveryServer implements DeliveryService.
type deliveryServer struct {
	tenantv1.UnimplementedDeliveryServiceServer
	store  *ingest.Store
	reader DeliveryReader
}

// ListDeliveries lists a Message's Deliveries in ID order (R-126). herald-api
// checks that the Message is the Tenant's, since it holds the Messages; the
// dispatcher checks the Tenant again, where the Deliveries are.
func (s *deliveryServer) ListDeliveries(ctx context.Context, req *tenantv1.ListDeliveriesRequest) (*tenantv1.ListDeliveriesResponse, error) {
	messageID, err := parseID("Message", req.GetMessageId())
	if err != nil {
		return nil, err
	}
	p, err := parsePage(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, err
	}
	if _, err := s.store.Message(ctx, tenantID(ctx), messageID); err != nil {
		return nil, err
	}
	if s.reader == nil {
		return nil, deliveryread.ErrUnavailable
	}
	// The first page has no Delivery before it: the nil UUID is below every ID.
	deliveries, err := s.reader.Deliveries(ctx, tenantID(ctx), messageID, p.last, p.fetch())
	if err != nil {
		return nil, err
	}
	// A dispatcher sends only valid IDs. One that doesn't is as good as one
	// that can't read.
	ids := make(map[*readv1.Delivery]uuid.UUID, len(deliveries))
	for _, d := range deliveries {
		id, err := uuid.Parse(d.GetId())
		if err != nil {
			return nil, fmt.Errorf("%w: Delivery ID %q: %w", deliveryread.ErrUnavailable, d.GetId(), err)
		}
		ids[d] = id
	}
	deliveries, next := cut(p, deliveries, func(d *readv1.Delivery) uuid.UUID { return ids[d] })
	resp := &tenantv1.ListDeliveriesResponse{NextPageToken: next}
	for _, d := range deliveries {
		resp.Deliveries = append(resp.Deliveries, &tenantv1.Delivery{
			Id: d.GetId(), MessageId: d.GetMessageId(), EndpointId: d.GetEndpointId(), State: d.GetState(),
		})
	}
	return resp, nil
}

// ListAttempts lists a Delivery's Attempts, oldest first (R-127). The
// dispatcher that holds the Delivery says whether it is the Tenant's.
func (s *deliveryServer) ListAttempts(ctx context.Context, req *tenantv1.ListAttemptsRequest) (*tenantv1.ListAttemptsResponse, error) {
	deliveryID, err := parseID("Delivery", req.GetDeliveryId())
	if err != nil {
		return nil, err
	}
	size, err := pageSize(req.GetPageSize())
	if err != nil {
		return nil, err
	}
	from, err := parseAttemptToken(req.GetPageToken())
	if err != nil {
		return nil, err
	}
	if s.reader == nil {
		return nil, deliveryread.ErrUnavailable
	}
	// One more than the page, for the position the next page starts at.
	attempts, err := s.reader.Attempts(ctx, tenantID(ctx), deliveryID, from.replay, from.number, size+1)
	if err != nil {
		return nil, err
	}
	resp := &tenantv1.ListAttemptsResponse{}
	if len(attempts) > int(size) {
		resp.NextPageToken = attemptToken(attemptPosition{attempts[size].GetReplay(), attempts[size].GetNumber()})
		attempts = attempts[:size]
	}
	for _, a := range attempts {
		resp.Attempts = append(resp.Attempts, &tenantv1.Attempt{
			Replay:     a.GetReplay(),
			Number:     a.GetNumber(),
			StartedAt:  a.GetStartedAt(),
			StatusCode: a.GetStatusCode(),
			LatencyMs:  a.GetLatencyMs(),
			// R-128: the body as text, each run of invalid bytes one U+FFFD.
			ResponseBody: strings.ToValidUTF8(string(a.GetResponseBody()), "�"),
			Error:        a.GetError(),
		})
	}
	return resp, nil
}

// attemptPosition is where an Attempt is in its Delivery's history: the
// Attempts are in order of replay, then number.
type attemptPosition struct{ replay, number int32 }

// attemptToken is the page_token of the page that starts at pos. Like every
// token it is opaque to clients, so the encoding can change.
func attemptToken(pos attemptPosition) string {
	var b [8]byte
	binary.BigEndian.PutUint32(b[:4], uint32(pos.replay))
	binary.BigEndian.PutUint32(b[4:], uint32(pos.number))
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// parseAttemptToken returns where the page a list Attempts call asks for
// starts: at the first Attempt for no token.
func parseAttemptToken(token string) (attemptPosition, error) {
	if token == "" {
		return attemptPosition{}, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(b) != 8 {
		return attemptPosition{}, status.Errorf(codes.InvalidArgument, "invalid page_token %q", token)
	}
	pos := attemptPosition{int32(binary.BigEndian.Uint32(b[:4])), int32(binary.BigEndian.Uint32(b[4:]))}
	if pos.replay < 0 || pos.number < 0 {
		return attemptPosition{}, status.Errorf(codes.InvalidArgument, "invalid page_token %q", token)
	}
	return pos, nil
}
