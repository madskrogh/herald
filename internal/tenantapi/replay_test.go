package tenantapi_test

import (
	"net/http"
	"testing"
	"time"
	"uuid"

	"github.com/google/go-cmp/cmp"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/testing/protocmp"

	"github.com/madskrogh/herald/internal/delivery"
	tenantv1 "github.com/madskrogh/herald/internal/gen/herald/tenant/v1"
)

func replayDelivery(deliveryID string) call {
	return call{
		grpcMethod: "/herald.tenant.v1.DeliveryService/ReplayDelivery",
		req:        &tenantv1.ReplayDeliveryRequest{DeliveryId: deliveryID},
		httpMethod: http.MethodPost,
		path:       "/v1/deliveries/" + deliveryID + "/replay",
	}
}

// handedOff creates a Message for the Tenant with the key, hands it off to a
// started dispatcher, and returns its first Delivery's ID and the Message's.
func handedOff(t *testing.T, a *api, key string) (deliveryID, messageID string) {
	t.Helper()
	messageID = sendMessage(t, a, key)
	a.relay(t)
	var deliveries tenantv1.ListDeliveriesResponse
	setup.mustInvoke(t, a, key, listDeliveries(messageID, 0, ""), &deliveries)
	return deliveries.GetDeliveries()[0].GetId(), messageID
}

// TestReplayDelivery fails a Delivery, replays it twice, and checks what each
// call returns, what the Delivery API shows afterwards, and that a replay of
// a pending Delivery is refused (R-132, R-133).
func TestReplayDelivery(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	for _, tr := range transports {
		t.Run(tr.name, func(t *testing.T) {
			t.Parallel()
			a := newAPI(t)
			d := a.startDispatcher(t)
			key := a.newTenant(t, "Acme")
			deliveryID, messageID := handedOff(t, a, key)
			list := listDeliveries(messageID, 0, "")
			var listed tenantv1.ListDeliveriesResponse
			tr.mustInvoke(t, a, key, list, &listed)
			endpointID := listed.GetDeliveries()[0].GetEndpointId()

			// Pending: refused, and nothing changes.
			if code := tr.invoke(t, a, "Bearer "+key, replayDelivery(deliveryID), nil); code != codes.FailedPrecondition {
				t.Errorf("replay of a pending Delivery: code = %s, want FailedPrecondition", code)
			}

			failed := delivery.Attempt{StartedAt: time.Now(), StatusCode: 500}
			d.finish(t, deliveryID, failed, delivery.Failed())
			for replay := int32(1); replay <= 2; replay++ {
				var got tenantv1.ReplayDeliveryResponse
				tr.mustInvoke(t, a, key, replayDelivery(deliveryID), &got)
				want := &tenantv1.ReplayDeliveryResponse{
					Delivery: &tenantv1.Delivery{Id: deliveryID, MessageId: messageID, EndpointId: endpointID, State: "pending"},
					Replay:   replay,
				}
				if diff := cmp.Diff(want, &got, protocmp.Transform()); diff != "" {
					t.Errorf("replay %d response (-want +got):\n%s", replay, diff)
				}
				// A second call while the replay is on its schedule is refused.
				if code := tr.invoke(t, a, "Bearer "+key, replayDelivery(deliveryID), nil); code != codes.FailedPrecondition {
					t.Errorf("replay %d again while pending: code = %s, want FailedPrecondition", replay, code)
				}
				if replay == 1 {
					d.finish(t, deliveryID, failed, delivery.Failed())
				}
			}

			var attempts tenantv1.ListAttemptsResponse
			tr.mustInvoke(t, a, key, listAttempts(deliveryID, 0, ""), &attempts)
			var got [][2]int32
			for _, at := range attempts.GetAttempts() {
				got = append(got, [2]int32{at.GetReplay(), at.GetNumber()})
			}
			if diff := cmp.Diff([][2]int32{{0, 1}, {1, 1}}, got); diff != "" {
				t.Errorf("Attempts as (replay, number) (-want +got):\n%s", diff)
			}
			tr.mustInvoke(t, a, key, list, &listed)
			if state := listed.GetDeliveries()[0].GetState(); state != "pending" {
				t.Errorf("Delivery state after replay = %q, want pending", state)
			}
		})
	}
}

// TestReplayASucceededDelivery replays a Delivery that succeeded.
func TestReplayASucceededDelivery(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	a := newAPI(t)
	d := a.startDispatcher(t)
	key := a.newTenant(t, "Acme")
	deliveryID, _ := handedOff(t, a, key)
	d.finish(t, deliveryID, delivery.Attempt{StartedAt: time.Now(), StatusCode: 200}, delivery.Succeeded())

	var got tenantv1.ReplayDeliveryResponse
	setup.mustInvoke(t, a, key, replayDelivery(deliveryID), &got)
	if got.GetReplay() != 1 || got.GetDelivery().GetState() != "pending" {
		t.Errorf("replay = %v, want replay 1 and a pending Delivery", &got)
	}
}

// TestReplayRefusesAMessageTooCloseToRetention replays Deliveries whose
// Message was accepted at several ages (R-136): with 25 hours of retention
// left needed, a Message with 26 hours left is replayed and one with 24 is
// refused, and a minute either side of 25 hours decides it.
func TestReplayRefusesAMessageTooCloseToRetention(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	tests := []struct {
		name string
		age  time.Duration
		want codes.Code
	}{
		{"1 day old", 24 * time.Hour, codes.OK},
		{"28 days old", 28 * 24 * time.Hour, codes.OK},
		{"26 hours of retention left", 30*24*time.Hour - 26*time.Hour, codes.OK},
		{"a minute more than 25 hours left", 30*24*time.Hour - 25*time.Hour - time.Minute, codes.OK},
		{"a minute less than 25 hours left", 30*24*time.Hour - 25*time.Hour + time.Minute, codes.FailedPrecondition},
		{"24 hours of retention left", 30*24*time.Hour - 24*time.Hour, codes.FailedPrecondition},
		{"29 days old", 29 * 24 * time.Hour, codes.FailedPrecondition},
		{"31 days old, past retention", 31 * 24 * time.Hour, codes.NotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			a := newAPI(t)
			d := a.startDispatcher(t)
			key := a.newTenant(t, "Acme")
			deliveryID, messageID := handedOff(t, a, key)
			d.finish(t, deliveryID, delivery.Attempt{StartedAt: time.Now(), StatusCode: 500}, delivery.Failed())
			a.clockOffset.Store(int64(tt.age))

			if code := transports[0].invoke(t, a, "Bearer "+key, replayDelivery(deliveryID), nil); code != tt.want {
				t.Errorf("replay of a Delivery whose Message is %s old: code = %s, want %s", tt.age, code, tt.want)
			}
			if tt.want == codes.NotFound {
				return // Gone (R-137): there is nothing left to list.
			}
			// A refused replay changes nothing: the Delivery stays failed.
			var listed tenantv1.ListDeliveriesResponse
			setup.mustInvoke(t, a, key, listDeliveries(messageID, 0, ""), &listed)
			wantState := "pending"
			if tt.want != codes.OK {
				wantState = "failed"
			}
			if got := listed.GetDeliveries()[0].GetState(); got != wantState {
				t.Errorf("state after the call = %q, want %q", got, wantState)
			}
		})
	}
}

// TestReplayOfOtherTenantsAndMissingDeliveriesIsNotFound has a positive
// control: the owner's replay works (R-23, R-132).
func TestReplayOfOtherTenantsAndMissingDeliveriesIsNotFound(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	a := newAPI(t)
	d := a.startDispatcher(t)
	owner := a.newTenant(t, "Acme")
	other := a.newTenant(t, "Globex")
	deliveryID, _ := handedOff(t, a, owner)
	d.finish(t, deliveryID, delivery.Attempt{StartedAt: time.Now(), StatusCode: 500}, delivery.Failed())

	for _, tr := range transports {
		if code := tr.invoke(t, a, "Bearer "+other, replayDelivery(deliveryID), nil); code != codes.NotFound {
			t.Errorf("%s: another Tenant's Delivery: code = %s, want NotFound", tr.name, code)
		}
		if code := tr.invoke(t, a, "Bearer "+owner, replayDelivery(uuid.NewV7().String()), nil); code != codes.NotFound {
			t.Errorf("%s: a Delivery that doesn't exist: code = %s, want NotFound", tr.name, code)
		}
	}
	// A Delivery that isn't handed off yet isn't one the dispatchers have.
	waiting, _ := a.ingestDelivery(t, owner)
	if code := transports[0].invoke(t, a, "Bearer "+owner, replayDelivery(waiting), nil); code != codes.NotFound {
		t.Errorf("a Delivery still in the Outbox: code = %s, want NotFound", code)
	}
	// Positive control: the owner's own Delivery replays.
	transports[0].mustInvoke(t, a, owner, replayDelivery(deliveryID), nil)
}

// TestReplayFailsWithoutADispatcher checks R-134: the call is Unavailable
// and a Delivery of another Tenant's is NotFound before anything is asked.
func TestReplayFailsWithoutADispatcher(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	a := newAPI(t)
	key := a.newTenant(t, "Acme")
	other := a.newTenant(t, "Globex")
	deliveryID, _ := a.ingestDelivery(t, key)

	for _, tr := range transports {
		if code := tr.invoke(t, a, "Bearer "+key, replayDelivery(deliveryID), nil); code != codes.Unavailable {
			t.Errorf("%s: code = %s, want Unavailable", tr.name, code)
		}
		if code := tr.invoke(t, a, "Bearer "+other, replayDelivery(deliveryID), nil); code != codes.NotFound {
			t.Errorf("%s: another Tenant's Delivery: code = %s, want NotFound", tr.name, code)
		}
	}
}

// ingestDelivery creates a Message for the Tenant and returns the ID of its
// first Delivery, as herald-api stores it, without a dispatcher.
func (a *api) ingestDelivery(t *testing.T, key string) (deliveryID, messageID string) {
	t.Helper()
	messageID = sendMessage(t, a, key)
	var id string
	err := a.pool.QueryRow(t.Context(), "SELECT id::text FROM ingest.deliveries WHERE message_id = $1 ORDER BY endpoint_id LIMIT 1", messageID).Scan(&id)
	if err != nil {
		t.Fatalf("read the Message's Delivery: %v", err)
	}
	return id, messageID
}

// TestReplayContinuesInATraceOfItsOwn checks R-135: the replay's span is a
// child of the call's, linked to the call that created the Message, and the
// call is a root of its own trace.
func TestReplayContinuesInATraceOfItsOwn(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	a := newAPI(t)
	d := a.startDispatcher(t)
	key := a.newTenant(t, "Acme")
	deliveryID, _ := handedOff(t, a, key)
	d.finish(t, deliveryID, delivery.Attempt{StartedAt: time.Now(), StatusCode: 500}, delivery.Failed())
	setup.mustInvoke(t, a, key, replayDelivery(deliveryID), nil)

	var replayCall, createCall string
	var createTrace string
	for _, s := range a.spans.Named("tenant_api.call") {
		switch s.Attributes["rpc.method"] {
		case "/herald.tenant.v1.DeliveryService/ReplayDelivery":
			replayCall = s.Context.SpanID().String()
		case "/herald.tenant.v1.MessageService/CreateMessage":
			createCall = s.Context.SpanID().String()
			createTrace = s.Context.TraceID().String()
		}
	}
	spans := a.spans.Named("replay_delivery")
	if len(spans) != 1 {
		t.Fatalf("got %d replay_delivery spans, want 1", len(spans))
	}
	s := spans[0]
	if got := s.Parent.SpanID().String(); got != replayCall {
		t.Errorf("replay_delivery's parent = %s, want the replay call's span %s", got, replayCall)
	}
	if len(s.Links) != 1 || s.Links[0].SpanID().String() != createCall || s.Links[0].TraceID().String() != createTrace {
		t.Errorf("replay_delivery's links = %v, want the create call's span %s", s.Links, createCall)
	}
	if s.Context.TraceID().String() == createTrace {
		t.Errorf("the replay is in the Message's trace %s, want a trace of its own", createTrace)
	}
}
