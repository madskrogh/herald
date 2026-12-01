package delivery_test

import (
	"errors"
	"log/slog"
	"testing"
	"time"
	"uuid"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"go.opentelemetry.io/otel/trace"

	"github.com/madskrogh/herald/internal/delivery"
	"github.com/madskrogh/herald/internal/deliveryread"
	replayv1 "github.com/madskrogh/herald/internal/gen/herald/replay/v1"
	"github.com/madskrogh/herald/internal/natstest"
	"github.com/madskrogh/herald/internal/signing"
	"github.com/madskrogh/herald/internal/telemetry"
)

// newSecret is a signing secret the Endpoint in workerBatch got after a
// rotation, base64("third-signing-secret-key").
const newSecret = "whsec_dGhpcmQtc2lnbmluZy1zZWNyZXQta2V5"

// failEveryAttempt runs the Delivery's retry schedule against an Endpoint that
// answers 500, from the clock's current time, until it has failed.
func (tw *testWorkers) failEveryAttempt(t *testing.T) {
	t.Helper()
	start := tw.clock.now()
	for _, after := range []time.Duration{0, 5 * time.Second, 65 * time.Second, 11*time.Minute + 5*time.Second,
		1*time.Hour + 11*time.Minute + 5*time.Second, 4*time.Hour + 11*time.Minute + 5*time.Second,
		10*time.Hour + 11*time.Minute + 5*time.Second, 22*time.Hour + 11*time.Minute + 5*time.Second} {
		tw.clock.set(start.Add(after))
		tw.runOnce(t)
	}
}

// secretsFor returns secrets encrypted for the Endpoint in workerBatch.
func (tw *testWorkers) secretsFor(t *testing.T, secrets ...string) [][]byte {
	t.Helper()
	var out [][]byte
	for _, s := range secrets {
		ciphertext, err := tw.keys.Encrypt([]byte(s), []byte(endpointID1))
		if err != nil {
			t.Fatalf("encrypt: %v", err)
		}
		out = append(out, ciphertext)
	}
	return out
}

// TestReplayStartsAFreshRetrySchedule fails a Delivery, replays it, and has
// the replay fail too: 8 Attempts of each, grouped by replay, with the same
// webhook-id, the replay's signed with the Endpoint's current secret only (R-12,
// R-14, R-15).
func TestReplayStartsAFreshRetrySchedule(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	rcv := newReceiver(t, 500)
	tw := newTestWorkers(t)
	tw.in.send(t, tw.workerBatch(t, rcv.URL()))
	id := uuid.MustParse(deliveryID1)
	tw.failEveryAttempt(t)

	tw.clock.set(now.Add(48 * time.Hour))
	replay, err := tw.in.store.Replay(t.Context(), uuid.MustParse(tenantID), id, tw.secretsFor(t, newSecret), "", tw.clock.now())
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	if replay != 1 {
		t.Errorf("Replay = %d, want 1", replay)
	}
	d, err := tw.in.store.Delivery(t.Context(), id)
	if err != nil {
		t.Fatalf("Delivery: %v", err)
	}
	if d.State != delivery.StatePending || d.Replay != 1 || !d.NextAttemptAt.Equal(tw.clock.now()) {
		t.Errorf("Delivery after replay is %q, replay %d, due %s; want pending, replay 1, due now", d.State, d.Replay, d.NextAttemptAt)
	}
	tw.failEveryAttempt(t)

	var want []delivery.Attempt
	for _, replay := range []int{0, 1} {
		for n := 1; n <= 8; n++ {
			want = append(want, delivery.Attempt{Replay: replay, Number: n, StatusCode: 500, ResponseBody: []byte("status 500")})
		}
	}
	got := attempts(t, tw.in.store, id)
	if diff := cmp.Diff(want, got, ignoreLatency, ignoreStartedAt); diff != "" {
		t.Errorf("Attempts (-want +got):\n%s", diff)
	}
	if d, _ := tw.in.store.Delivery(t.Context(), id); d.State != delivery.StateFailed {
		t.Errorf("state after the replay's schedule ran out = %q, want failed", d.State)
	}

	requests := rcv.received()
	if len(requests) != 16 {
		t.Fatalf("receiver got %d requests, want 16", len(requests))
	}
	for i, req := range requests {
		if got := req.header.Get("webhook-id"); got != messageID1 {
			t.Errorf("request %d: webhook-id = %q, want the Message's ID", i+1, got)
		}
		if i < 8 {
			continue
		}
		// The replay's requests carry a signature of the current secret only.
		if err := signing.Verify(newSecret, req.header, req.body, got[i].StartedAt); err != nil {
			t.Errorf("request %d: verify with the current secret: %v", i+1, err)
		}
		for _, old := range signingSecrets {
			if err := signing.Verify(old, req.header, req.body, got[i].StartedAt); err == nil {
				t.Errorf("request %d: verifies with a secret the Endpoint no longer has", i+1)
			}
		}
	}
}

// TestReplayASucceededDelivery replays a Delivery whose first Attempt
// succeeded.
func TestReplayASucceededDelivery(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	rcv := newReceiver(t, 200)
	tw := newTestWorkers(t)
	tw.in.send(t, tw.workerBatch(t, rcv.URL()))
	id := uuid.MustParse(deliveryID1)
	tw.runOnce(t)

	tw.clock.set(now.Add(time.Hour))
	replay, err := tw.in.store.Replay(t.Context(), uuid.MustParse(tenantID), id, tw.secretsFor(t, signingSecrets[0]), "", tw.clock.now())
	if err != nil || replay != 1 {
		t.Fatalf("Replay = %d, %v; want 1, nil", replay, err)
	}
	tw.runOnce(t)

	want := []delivery.Attempt{
		{Replay: 0, Number: 1, StatusCode: 200, ResponseBody: []byte{}},
		{Replay: 1, Number: 1, StatusCode: 200, ResponseBody: []byte{}},
	}
	if diff := cmp.Diff(want, attempts(t, tw.in.store, id), ignoreLatency, ignoreStartedAt); diff != "" {
		t.Errorf("Attempts (-want +got):\n%s", diff)
	}
	if d, _ := tw.in.store.Delivery(t.Context(), id); d.State != delivery.StateSucceeded {
		t.Errorf("state = %q, want succeeded", d.State)
	}
}

// TestReplayRefusesWhatItMustNot checks the Deliveries a replay leaves as they
// are (R-133): a pending one, one of another Tenant's, and one that isn't
// stored.
func TestReplayRefusesWhatItMustNot(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	tw := newTestWorkers(t)
	tw.in.send(t, tw.workerBatch(t, newReceiver(t, 500).URL()))
	tw.runOnce(t) // Attempt 1 fails: the Delivery is still pending.
	secrets := tw.secretsFor(t, newSecret)

	tests := []struct {
		name     string
		tenantID string
		id       string
		want     error
	}{
		{"a pending Delivery", tenantID, deliveryID1, delivery.ErrNotReplayable},
		{"another Tenant's Delivery", otherTenantID, deliveryID1, delivery.ErrNotFound},
		{"a Delivery that isn't stored", tenantID, "0190a5e4-0000-7000-8000-0000000000ff", delivery.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tw.in.store.Replay(t.Context(), uuid.MustParse(tt.tenantID), uuid.MustParse(tt.id), secrets, "", tw.clock.now())
			if !errors.Is(err, tt.want) {
				t.Errorf("Replay error = %v, want %v", err, tt.want)
			}
		})
	}
	d, err := tw.in.store.Delivery(t.Context(), uuid.MustParse(deliveryID1))
	if err != nil {
		t.Fatalf("Delivery: %v", err)
	}
	if d.State != delivery.StatePending || d.Replay != 0 {
		t.Errorf("Delivery is %q, replay %d after refused replays; want pending, replay 0", d.State, d.Replay)
	}
}

// TestRacingReplaysReplayOnce makes concurrent replay calls for one Delivery:
// exactly one succeeds (R-133).
func TestRacingReplaysReplayOnce(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	tw := newTestWorkers(t)
	tw.in.send(t, tw.workerBatch(t, newReceiver(t, 200).URL()))
	tw.runOnce(t)
	secrets := tw.secretsFor(t, newSecret)

	const calls = 8
	errs := make(chan error, calls)
	for range calls {
		go func() {
			_, err := tw.in.store.Replay(t.Context(), uuid.MustParse(tenantID), uuid.MustParse(deliveryID1), secrets, "", tw.clock.now())
			errs <- err
		}()
	}
	var replayed, refused int
	for range calls {
		switch err := <-errs; {
		case err == nil:
			replayed++
		case errors.Is(err, delivery.ErrNotReplayable):
			refused++
		default:
			t.Errorf("Replay: %v", err)
		}
	}
	if replayed != 1 || refused != calls-1 {
		t.Errorf("%d replays succeeded and %d were refused, want 1 and %d", replayed, refused, calls-1)
	}
	if d, _ := tw.in.store.Delivery(t.Context(), uuid.MustParse(deliveryID1)); d.Replay != 1 {
		t.Errorf("Delivery is on replay %d, want 1", d.Replay)
	}
}

// TestReplayerAnswersAndTracesTheReplay sends replay requests over NATS with a
// call's trace context: the span is the call's child, links to the Message's
// trace, and the replay's Attempts are its children, in a trace of their own.
func TestReplayerAnswersAndTracesTheReplay(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	const (
		call    = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"
		message = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	)
	rcv := newReceiver(t, 200)
	tw := newTestWorkers(t)
	tw.in.send(t, tw.workerBatch(t, rcv.URL()))
	tw.runOnce(t)
	subject := natstest.Subject(t)
	sub, err := delivery.NewReplayer(tw.in.store, tw.clock.now, tw.in.spans.Provider, slog.New(slog.DiscardHandler)).
		Subscribe(t.Context(), tw.in.nc, subject, deliveryread.QueueGroup)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	t.Cleanup(func() { _ = sub.Unsubscribe() })
	ask := func(tenant, id string, secrets [][]byte) *replayv1.ReplayDeliveryReply {
		t.Helper()
		reply := &replayv1.ReplayDeliveryReply{}
		(&testReader{in: tw.in}).request(t, subject, call,
			&replayv1.ReplayDeliveryRequest{TenantId: tenant, DeliveryId: id, SigningSecrets: secrets, MessageTraceparent: message}, reply)
		return reply
	}
	secrets := tw.secretsFor(t, newSecret)

	tests := []struct {
		name string
		got  *replayv1.ReplayDeliveryReply
		want *replayv1.ReplayDeliveryReply
	}{
		{"another Tenant's Delivery", ask(otherTenantID, deliveryID1, secrets), &replayv1.ReplayDeliveryReply{NotFound: true}},
		{"no signing secret", ask(tenantID, deliveryID1, nil), &replayv1.ReplayDeliveryReply{Error: "no signing secrets"}},
		{"a Delivery of the Tenant's", ask(tenantID, deliveryID1, secrets), &replayv1.ReplayDeliveryReply{Replayed: true, Replay: 1}},
		{"the same, now pending", ask(tenantID, deliveryID1, secrets), &replayv1.ReplayDeliveryReply{NotReplayable: true}},
	}
	for _, tt := range tests {
		if diff := cmp.Diff(tt.want, tt.got, cmpProto); diff != "" {
			t.Errorf("%s: reply (-want +got):\n%s", tt.name, diff)
		}
	}
	tw.runOnce(t)

	type got struct {
		Parent, Link string
		Attributes   map[string]string
	}
	var spans []got
	for _, s := range tw.in.spans.Named(telemetry.SpanReplayDelivery) {
		link := ""
		if len(s.Links) == 1 {
			link = traceParent(s.Links[0])
		}
		spans = append(spans, got{traceParent(s.Parent), link, s.Attributes})
	}
	attrs := func(replay, outcome string) map[string]string {
		return map[string]string{"herald.tenant_id": tenantID, "herald.delivery_id": deliveryID1, "herald.replay": replay, "herald.outcome": outcome, "herald.error": ""}
	}
	want := []got{
		{call, message, func() map[string]string {
			a := attrs("0", "not_found")
			a["herald.tenant_id"] = otherTenantID
			return a
		}()},
		{call, message, attrs("1", "replayed")},
		{call, message, attrs("0", "not_replayable")},
	}
	if diff := cmp.Diff(want, spans); diff != "" {
		t.Errorf("replay spans (-want +got):\n%s", diff)
	}

	replaySpan := tw.in.spans.Named(telemetry.SpanReplayDelivery)[1]
	var replayed []trace.SpanContext
	for _, a := range tw.in.spans.Named(telemetry.SpanAttempt) {
		if a.Attributes["herald.replay"] == "1" {
			replayed = append(replayed, a.Parent)
			if a.Context.TraceID() != replaySpan.Context.TraceID() {
				t.Errorf("replay's Attempt in trace %s, want the replay's %s", a.Context.TraceID(), replaySpan.Context.TraceID())
			}
		}
	}
	if len(replayed) != 1 || replayed[0].SpanID() != replaySpan.Context.SpanID() {
		t.Errorf("the replay's Attempts have parents %v, want one with the replay span as its parent", replayed)
	}
}

// ignoreStartedAt leaves out when an Attempt started, which these tests
// don't pin.
var ignoreStartedAt = cmpopts.IgnoreFields(delivery.Attempt{}, "StartedAt")
