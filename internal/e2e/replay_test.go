package e2e_test

import (
	"testing"
	"uuid"

	gocmp "github.com/google/go-cmp/cmp"

	"github.com/madskrogh/herald/internal/e2e"
	"github.com/madskrogh/herald/internal/endpointtest"
)

// TestReplayIsATraceOfItsOwnLinkedToTheMessages fails a Delivery 8 times,
// replays it to an Endpoint that now answers, and reads back what the Tenant
// API and ClickHouse hold (R-14, R-132, R-135): the Attempts grouped by replay,
// the same webhook-id, and the replay's Attempts in a trace of the replay
// call's, linked to the call that created the Message.
func TestReplayIsATraceOfItsOwnLinkedToTheMessages(t *testing.T) {
	t.Parallel()
	ctx, tenant, app := setup(t)
	ep := stack.Endpoints.NewEndpoint(endpointtest.FailTimes(8))
	if _, err := tenant.CreateEndpoint(ctx, app, ep); err != nil {
		t.Fatalf("CreateEndpoint: %v", err)
	}
	const payload = `{"invoice": 42}`
	messageID := sendMessage(ctx, t, tenant, app, payload, "")
	id := uuid.MustParse(messageID)
	deliveries, err := tenant.WaitFinishedDeliveries(ctx, id)
	if err != nil {
		t.Fatalf("WaitFinishedDeliveries: %v", err)
	}
	if len(deliveries) != 1 || deliveries[0].State != e2e.StateFailed {
		t.Fatalf("Deliveries = %+v, want one failed", deliveries)
	}

	replay, err := tenant.ReplayDelivery(ctx, deliveries[0].ID)
	if err != nil {
		t.Fatalf("ReplayDelivery: %v", err)
	}
	if replay != 1 {
		t.Errorf("replay = %d, want 1", replay)
	}
	deliveries, err = tenant.WaitFinishedDeliveries(ctx, id)
	if err != nil {
		t.Fatalf("WaitFinishedDeliveries after the replay: %v", err)
	}
	if deliveries[0].State != e2e.StateSucceeded {
		t.Fatalf("Delivery after the replay is %s, want succeeded", deliveries[0].State)
	}

	recorded, err := tenant.WaitAttempts(ctx, deliveries[0].ID, 9)
	if err != nil {
		t.Fatalf("WaitAttempts: %v", err)
	}
	var got [][2]int
	for _, a := range recorded {
		got = append(got, [2]int{a.Replay, a.Number})
	}
	want := [][2]int{{0, 1}, {0, 2}, {0, 3}, {0, 4}, {0, 5}, {0, 6}, {0, 7}, {0, 8}, {1, 1}}
	if diff := gocmp.Diff(want, got); diff != "" {
		t.Errorf("Attempts as (replay, number) (-want +got):\n%s", diff)
	}
	checkSigned(t, waitAttempts(ctx, t, ep, 9), messageID, payload)

	// The Message's trace: the call, the handoff, the store and 8 Attempts.
	trace, err := stack.WaitMessageTrace(ctx, messageID, 11)
	if err != nil {
		t.Fatalf("WaitMessageTrace: %v", err)
	}
	byName := map[string][]e2e.Span{}
	for _, s := range trace {
		byName[s.Name] = append(byName[s.Name], s)
	}
	create := only(t, byName, "tenant_api.call")
	if n := len(byName["attempt"]); n != 8 {
		t.Errorf("Message's trace holds %d Attempts, want its 8 of the original schedule", n)
	}

	// The replay: the span that links to the Message's call is in a trace of
	// its own, with the replay call as its parent and every Attempt below it.
	linked, err := stack.WaitBatchesLinkedTo(ctx, create.SpanID)
	if err != nil {
		t.Fatalf("WaitBatchesLinkedTo: %v", err)
	}
	if len(linked) != 1 || linked[0].Name != "replay_delivery" {
		t.Fatalf("spans linked to the Message's call = %+v, want one replay_delivery", linked)
	}
	replaySpan := linked[0]
	if replaySpan.TraceID == create.TraceID {
		t.Errorf("replay is in the Message's trace %s, want a trace of its own", create.TraceID)
	}
	spans, err := stack.WaitSpans(ctx, replaySpan.TraceID)
	if err != nil {
		t.Fatalf("WaitSpans: %v", err)
	}
	for len(spans) < 3 {
		if spans, err = stack.WaitSpans(ctx, replaySpan.TraceID); err != nil {
			t.Fatalf("WaitSpans: %v", err)
		}
	}
	problems, err := e2e.SchemaProblems(spans)
	if err != nil {
		t.Fatalf("SchemaProblems: %v", err)
	}
	for _, s := range spans {
		for _, err := range problems[s.SpanID] {
			t.Errorf("span schema: %v", err)
		}
	}
	replayByName := map[string][]e2e.Span{}
	for _, s := range spans {
		replayByName[s.Name] = append(replayByName[s.Name], s)
	}
	call := only(t, replayByName, "tenant_api.call")
	attempt := only(t, replayByName, "attempt")
	if call.ParentSpanID != "" || call.Attributes["rpc.method"] != "/herald.tenant.v1.DeliveryService/ReplayDelivery" {
		t.Errorf("replay call span = parent %q, method %q; want a root ReplayDelivery call", call.ParentSpanID, call.Attributes["rpc.method"])
	}
	if replaySpan.ParentSpanID != call.SpanID || replaySpan.ServiceName != "herald-dispatcher" || replaySpan.Attributes["herald.replay"] != "1" {
		t.Errorf("replay_delivery span = %+v, want a child of the replay call from herald-dispatcher, with herald.replay 1", replaySpan)
	}
	if attempt.ParentSpanID != replaySpan.SpanID || attempt.Attributes["herald.replay"] != "1" || attempt.Attributes["herald.attempt"] != "1" || attempt.Attributes["herald.outcome"] != "succeeded" {
		t.Errorf("replay's Attempt span = %+v, want a succeeded Attempt 1 of replay 1, a child of replay_delivery", attempt)
	}
}
