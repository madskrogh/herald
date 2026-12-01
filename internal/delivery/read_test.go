package delivery_test

import (
	"log/slog"
	"testing"
	"time"
	"uuid"

	"github.com/google/go-cmp/cmp"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/madskrogh/herald/internal/delivery"
	"github.com/madskrogh/herald/internal/deliveryread"
	readv1 "github.com/madskrogh/herald/internal/gen/herald/read/v1"
	"github.com/madskrogh/herald/internal/natstest"
	"github.com/madskrogh/herald/internal/telemetry"
)

// otherTenantID is a Tenant none of testBatch's Messages are for.
const otherTenantID = "0190a5e4-0000-7000-8000-000000000002"

// testReader is a Reader on the intake's database, with subjects of its own.
type testReader struct {
	in       *testIntake
	subjects deliveryread.Subjects
}

func newTestReader(t *testing.T, in *testIntake) *testReader {
	t.Helper()
	subjects := deliveryread.Subjects{Deliveries: natstest.Subject(t), Attempts: natstest.Subject(t)}
	reader := delivery.NewReader(in.store, in.spans.Provider, slog.New(slog.DiscardHandler))
	subs, err := reader.Subscribe(t.Context(), in.nc, subjects, deliveryread.QueueGroup)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	t.Cleanup(func() {
		for _, sub := range subs {
			_ = sub.Unsubscribe()
		}
	})
	return &testReader{in: in, subjects: subjects}
}

// request sends req to subject, with traceparent in its headers unless it is
// empty, and decodes the reply into reply.
func (r *testReader) request(t *testing.T, subject, traceparent string, req, reply proto.Message) {
	t.Helper()
	data, err := proto.Marshal(req)
	if err != nil {
		t.Fatalf("encode request: %v", err)
	}
	msg := nats.NewMsg(subject)
	msg.Data = data
	if traceparent != "" {
		msg.Header.Set("traceparent", traceparent)
	}
	resp, err := r.in.nc.RequestMsg(msg, replyTimeout)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if err := proto.Unmarshal(resp.Data, reply); err != nil {
		t.Fatalf("decode reply: %v", err)
	}
}

func (r *testReader) deliveries(t *testing.T, req *readv1.ListDeliveriesRequest) *readv1.ListDeliveriesReply {
	t.Helper()
	reply := &readv1.ListDeliveriesReply{}
	r.request(t, r.subjects.Deliveries, "", req, reply)
	return reply
}

func (r *testReader) attempts(t *testing.T, req *readv1.ListAttemptsRequest) *readv1.ListAttemptsReply {
	t.Helper()
	reply := &readv1.ListAttemptsReply{}
	r.request(t, r.subjects.Attempts, "", req, reply)
	return reply
}

// TestReaderListsAMessagesDeliveries has one Delivery of a Message succeed
// while its other waits, and reads them in ID order, a page at a time.
func TestReaderListsAMessagesDeliveries(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	in := newTestIntake(t.Context(), t)
	in.send(t, testBatch())
	lease := leaseOf(t, claim(t, in.store, now, 10), deliveryID1)
	if err := in.store.Record(t.Context(), lease, delivery.Attempt{StartedAt: now, StatusCode: 200}, delivery.Succeeded()); err != nil {
		t.Fatalf("Record: %v", err)
	}
	r := newTestReader(t, in)

	d1 := &readv1.Delivery{Id: deliveryID1, MessageId: messageID1, EndpointId: endpointID1, State: "succeeded"}
	d2 := &readv1.Delivery{Id: deliveryID2, MessageId: messageID1, EndpointId: endpointID2, State: "pending"}
	tests := []struct {
		name string
		req  *readv1.ListDeliveriesRequest
		want []*readv1.Delivery
	}{
		{"all", &readv1.ListDeliveriesRequest{TenantId: tenantID, MessageId: messageID1, Limit: 10}, []*readv1.Delivery{d1, d2}},
		{"first page", &readv1.ListDeliveriesRequest{TenantId: tenantID, MessageId: messageID1, Limit: 1}, []*readv1.Delivery{d1}},
		{"second page", &readv1.ListDeliveriesRequest{TenantId: tenantID, MessageId: messageID1, After: deliveryID1, Limit: 1}, []*readv1.Delivery{d2}},
		{"past the last", &readv1.ListDeliveriesRequest{TenantId: tenantID, MessageId: messageID1, After: deliveryID2, Limit: 1}, nil},
		{"another Tenant's Message", &readv1.ListDeliveriesRequest{TenantId: otherTenantID, MessageId: messageID1, Limit: 10}, nil},
		{"a Message that isn't stored", &readv1.ListDeliveriesRequest{TenantId: tenantID, MessageId: "0190a5e4-0000-7000-8000-0000000000ff", Limit: 10}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := r.deliveries(t, tt.req)
			want := &readv1.ListDeliveriesReply{Read: true, Deliveries: tt.want}
			if diff := cmp.Diff(want, got, cmpProto); diff != "" {
				t.Errorf("reply (-want +got):\n%s", diff)
			}
		})
	}
}

// TestReaderRefusesARequestItCannotRead checks that a request with an ID that
// isn't a UUID is answered as not read, not as an empty list.
func TestReaderRefusesARequestItCannotRead(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	in := newTestIntake(t.Context(), t)
	r := newTestReader(t, in)

	got := r.deliveries(t, &readv1.ListDeliveriesRequest{TenantId: "not-a-uuid", MessageId: messageID1, Limit: 10})
	if got.GetRead() || got.GetError() == "" {
		t.Errorf("ListDeliveries with a bad Tenant ID = %v, want not read, with an error", got)
	}
	for _, limit := range []int32{0, -1, 203} {
		got := r.deliveries(t, &readv1.ListDeliveriesRequest{TenantId: tenantID, MessageId: messageID1, Limit: limit})
		if got.GetRead() || got.GetError() == "" {
			t.Errorf("ListDeliveries with limit %d = %v, want not read, with an error", limit, got)
		}
		gotLimit := r.attempts(t, &readv1.ListAttemptsRequest{TenantId: tenantID, DeliveryId: deliveryID1, Limit: limit})
		if gotLimit.GetRead() || gotLimit.GetNotFound() || gotLimit.GetError() == "" {
			t.Errorf("ListAttempts with limit %d = %v, want not read, with an error", limit, gotLimit)
		}
	}
	gotAttempts := r.attempts(t, &readv1.ListAttemptsRequest{TenantId: tenantID, DeliveryId: "not-a-uuid", Limit: 10})
	if gotAttempts.GetRead() || gotAttempts.GetNotFound() || gotAttempts.GetError() == "" {
		t.Errorf("ListAttempts with a bad Delivery ID = %v, want not read, with an error", gotAttempts)
	}
}

// TestReaderListsADeliverysAttempts has a Delivery fail once, then succeed,
// and reads its Attempts oldest first.
func TestReaderListsADeliverysAttempts(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	in := newTestIntake(t.Context(), t)
	in.send(t, testBatch())
	first := now.Add(time.Second)
	lease := leaseOf(t, claim(t, in.store, now, 10), deliveryID1)
	body := []byte{'b', 0xff, 'd'}
	if err := in.store.Record(t.Context(), lease, delivery.Attempt{StartedAt: first, StatusCode: 500, Latency: 30 * time.Millisecond, ResponseBody: body}, delivery.RetryAt(now.Add(time.Minute))); err != nil {
		t.Fatalf("Record 1: %v", err)
	}
	second := now.Add(2 * time.Minute)
	lease = leaseOf(t, claim(t, in.store, second, 10), deliveryID1)
	if err := in.store.Record(t.Context(), lease, delivery.Attempt{StartedAt: second, Error: "connection refused"}, delivery.Succeeded()); err != nil {
		t.Fatalf("Record 2: %v", err)
	}
	r := newTestReader(t, in)

	a1 := &readv1.Attempt{Number: 1, StartedAt: timestamppb.New(first), StatusCode: 500, LatencyMs: 30, ResponseBody: body}
	a2 := &readv1.Attempt{Number: 2, StartedAt: timestamppb.New(second), ResponseBody: []byte{}, Error: "connection refused"}
	tests := []struct {
		name string
		req  *readv1.ListAttemptsRequest
		want *readv1.ListAttemptsReply
	}{
		{"all", &readv1.ListAttemptsRequest{TenantId: tenantID, DeliveryId: deliveryID1, Limit: 10}, &readv1.ListAttemptsReply{Read: true, Attempts: []*readv1.Attempt{a1, a2}}},
		{"first page", &readv1.ListAttemptsRequest{TenantId: tenantID, DeliveryId: deliveryID1, Limit: 1}, &readv1.ListAttemptsReply{Read: true, Attempts: []*readv1.Attempt{a1}}},
		{"second page", &readv1.ListAttemptsRequest{TenantId: tenantID, DeliveryId: deliveryID1, FromNumber: 2, Limit: 1}, &readv1.ListAttemptsReply{Read: true, Attempts: []*readv1.Attempt{a2}}},
		{"a Delivery with no Attempts", &readv1.ListAttemptsRequest{TenantId: tenantID, DeliveryId: deliveryID2, Limit: 10}, &readv1.ListAttemptsReply{Read: true}},
		{"another Tenant's Delivery", &readv1.ListAttemptsRequest{TenantId: otherTenantID, DeliveryId: deliveryID1, Limit: 10}, &readv1.ListAttemptsReply{NotFound: true}},
		{"a Delivery that isn't stored", &readv1.ListAttemptsRequest{TenantId: tenantID, DeliveryId: "0190a5e4-0000-7000-8000-0000000000ff", Limit: 10}, &readv1.ListAttemptsReply{NotFound: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := r.attempts(t, tt.req)
			if diff := cmp.Diff(tt.want, got, cmpProto); diff != "" {
				t.Errorf("reply (-want +got):\n%s", diff)
			}
		})
	}
}

// TestReaderContinuesTheCallsTrace sends requests with a call's trace
// context, and checks the spans that answer them.
func TestReaderContinuesTheCallsTrace(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	const call = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"
	in := newTestIntake(t.Context(), t)
	in.send(t, testBatch())
	r := newTestReader(t, in)

	r.request(t, r.subjects.Deliveries, call, &readv1.ListDeliveriesRequest{TenantId: tenantID, MessageId: messageID1, Limit: 10}, &readv1.ListDeliveriesReply{})
	r.request(t, r.subjects.Attempts, call, &readv1.ListAttemptsRequest{TenantId: tenantID, DeliveryId: deliveryID1, Limit: 10}, &readv1.ListAttemptsReply{})
	r.request(t, r.subjects.Attempts, call, &readv1.ListAttemptsRequest{TenantId: otherTenantID, DeliveryId: deliveryID1, Limit: 10}, &readv1.ListAttemptsReply{})

	type got struct {
		Parent     string
		Attributes map[string]string
	}
	var spans []got
	for _, name := range []string{telemetry.SpanReadDeliveries, telemetry.SpanReadAttempts} {
		for _, s := range in.spans.Named(name) {
			spans = append(spans, got{Parent: traceParent(s.Parent), Attributes: s.Attributes})
		}
	}
	want := []got{
		{call, map[string]string{"herald.tenant_id": tenantID, "herald.message_id": messageID1, "herald.outcome": "read", "herald.error": ""}},
		{call, map[string]string{"herald.tenant_id": tenantID, "herald.delivery_id": deliveryID1, "herald.outcome": "read", "herald.error": ""}},
		{call, map[string]string{"herald.tenant_id": otherTenantID, "herald.delivery_id": deliveryID1, "herald.outcome": "not_found", "herald.error": ""}},
	}
	if diff := cmp.Diff(want, spans); diff != "" {
		t.Errorf("read spans (-want +got):\n%s", diff)
	}
}

// TestReaderListsAttemptsByReplayThenNumber has a Delivery succeed, be
// replayed and fail once, and reads its Attempts from each position.
func TestReaderListsAttemptsByReplayThenNumber(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	in := newTestIntake(t.Context(), t)
	in.send(t, testBatch())
	lease := leaseOf(t, claim(t, in.store, now, 10), deliveryID1)
	if err := in.store.Record(t.Context(), lease, delivery.Attempt{StartedAt: now, StatusCode: 200}, delivery.Succeeded()); err != nil {
		t.Fatalf("Record 1: %v", err)
	}
	later := now.Add(time.Hour)
	if _, err := in.store.Replay(t.Context(), uuid.MustParse(tenantID), uuid.MustParse(deliveryID1), [][]byte{[]byte("ciphertext")}, "", later); err != nil {
		t.Fatalf("Replay: %v", err)
	}
	lease = leaseOf(t, claim(t, in.store, later, 10), deliveryID1)
	if err := in.store.Record(t.Context(), lease, delivery.Attempt{StartedAt: later, StatusCode: 500}, delivery.RetryAt(later.Add(time.Minute))); err != nil {
		t.Fatalf("Record 2: %v", err)
	}
	r := newTestReader(t, in)

	a01 := &readv1.Attempt{Replay: 0, Number: 1, StartedAt: timestamppb.New(now), StatusCode: 200, ResponseBody: []byte{}}
	a11 := &readv1.Attempt{Replay: 1, Number: 1, StartedAt: timestamppb.New(later), StatusCode: 500, ResponseBody: []byte{}}
	tests := []struct {
		name                   string
		fromReplay, fromNumber int32
		want                   []*readv1.Attempt
	}{
		{"from the start", 0, 0, []*readv1.Attempt{a01, a11}},
		{"from the replay", 1, 0, []*readv1.Attempt{a11}},
		{"after the first Attempt of the original schedule", 0, 2, []*readv1.Attempt{a11}},
		{"after the replay's first", 1, 2, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := r.attempts(t, &readv1.ListAttemptsRequest{TenantId: tenantID, DeliveryId: deliveryID1, FromReplay: tt.fromReplay, FromNumber: tt.fromNumber, Limit: 10})
			if diff := cmp.Diff(&readv1.ListAttemptsReply{Read: true, Attempts: tt.want}, got, cmpProto); diff != "" {
				t.Errorf("reply (-want +got):\n%s", diff)
			}
		})
	}
}
