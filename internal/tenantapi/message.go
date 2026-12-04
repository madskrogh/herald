package tenantapi

import (
	"context"
	"errors"
	"time"
	"uuid"

	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/madskrogh/herald/internal/eventtype"
	tenantv1 "github.com/madskrogh/herald/internal/gen/herald/tenant/v1"
	"github.com/madskrogh/herald/internal/ingest"
	"github.com/madskrogh/herald/internal/telemetry"
)

// messageServer implements MessageService.
type messageServer struct {
	tenantv1.UnimplementedMessageServiceServer
	store *ingest.Store
	// now tells the current time: when a Message is accepted, and which
	// Messages are older than retention (R-137).
	now func() time.Time
}

func (s *messageServer) CreateMessage(ctx context.Context, req *tenantv1.CreateMessageRequest) (*tenantv1.CreateMessageResponse, error) {
	applicationID, err := parseID("Application", req.GetApplicationId())
	if err != nil {
		return nil, err
	}
	et, err := eventtype.ParseEventType(req.GetEventType())
	if err != nil {
		return nil, invalidArgument(err)
	}
	if err := checkPayload(req.GetPayload()); err != nil {
		return nil, err
	}
	key, err := idempotencyKey(ctx)
	if err != nil {
		return nil, err
	}
	msg, _, err := s.store.CreateMessage(ctx, ingest.NewMessage{
		TenantID:       tenantID(ctx),
		ApplicationID:  applicationID,
		EventType:      et,
		Payload:        []byte(req.GetPayload()),
		IdempotencyKey: key,
		TraceParent:    telemetry.TraceParent(ctx),
	}, s.now())
	if err != nil {
		return nil, err
	}
	return &tenantv1.CreateMessageResponse{Message: toMessage(msg)}, nil
}

func (s *messageServer) GetMessage(ctx context.Context, req *tenantv1.GetMessageRequest) (*tenantv1.GetMessageResponse, error) {
	id, err := parseID("Message", req.GetId())
	if err != nil {
		return nil, err
	}
	msg, err := s.store.Message(ctx, tenantID(ctx), id, s.now())
	if err != nil {
		return nil, err
	}
	return &tenantv1.GetMessageResponse{Message: toMessage(msg)}, nil
}

// ListMessages lists an Application's Messages newest first (R-123), so its
// pages run backwards through the IDs: each page's token holds the last ID
// it returned, and the next page starts before it.
func (s *messageServer) ListMessages(ctx context.Context, req *tenantv1.ListMessagesRequest) (*tenantv1.ListMessagesResponse, error) {
	applicationID, err := parseID("Application", req.GetApplicationId())
	if err != nil {
		return nil, err
	}
	p, err := parsePage(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, err
	}
	before := p.last
	if p.first {
		// The first page: every ID is below the maximum.
		before = uuid.Max()
	}
	messages, err := s.store.ListMessages(ctx, tenantID(ctx), applicationID, before, p.fetch(), s.now())
	if err != nil {
		return nil, err
	}
	messages, next := cut(p, messages, func(msg ingest.Message) uuid.UUID { return msg.ID })
	resp := &tenantv1.ListMessagesResponse{NextPageToken: next}
	for _, msg := range messages {
		resp.Messages = append(resp.Messages, toMessage(msg))
	}
	return resp, nil
}

// idempotencyKeyMetadata is the gRPC metadata key of a call's
// Idempotency-Key. The REST gateway forwards the Idempotency-Key header as it.
const idempotencyKeyMetadata = "idempotency-key"

// idempotencyKey returns the call's Idempotency-Key, or empty if it has none.
func idempotencyKey(ctx context.Context) (string, error) {
	values := metadata.ValueFromIncomingContext(ctx, idempotencyKeyMetadata)
	switch {
	case len(values) == 0:
		return "", nil
	case len(values) > 1:
		return "", invalidArgument(errors.New("want at most one Idempotency-Key"))
	}
	if err := checkIdempotencyKey(values[0]); err != nil {
		return "", invalidArgument(err)
	}
	return values[0], nil
}

func toMessage(msg ingest.Message) *tenantv1.Message {
	return &tenantv1.Message{
		Id:            msg.ID.String(),
		ApplicationId: msg.ApplicationID.String(),
		EventType:     msg.EventType,
		Payload:       string(msg.Payload),
		CreatedAt:     timestamppb.New(msg.CreatedAt),
		Status:        messageStatus(msg),
	}
}

// The values of a Message's status (R-121): the glossary's terms, in
// lowercase, the same over gRPC and REST.
const (
	statusOutbox    = "outbox"
	statusHandedOff = "handed_off"
	statusParked    = "parked"
)

// messageStatus says where msg is. The dispatcher's error for a Parked
// Message stays out of it (R-122): it describes Herald's internals, and is
// for operators.
func messageStatus(msg ingest.Message) string {
	switch {
	case !msg.ParkedAt.IsZero():
		return statusParked
	case !msg.HandedOffAt.IsZero():
		return statusHandedOff
	default:
		return statusOutbox
	}
}
