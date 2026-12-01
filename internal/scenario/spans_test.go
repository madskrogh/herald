package scenario_test

import (
	"fmt"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/madskrogh/herald/internal/e2e"
	"github.com/madskrogh/herald/internal/endpointtest"
	"github.com/madskrogh/herald/internal/scenario"
	"github.com/madskrogh/herald/internal/spanschema"
)

const (
	tenantID      = "0198a1b2-0000-7000-8000-0000000000aa"
	applicationID = "0198a1b2-0000-7000-8000-0000000000bb"
)

// spanRun returns finalRun's Observations and the spans a build that keeps
// every rule emits for them: a trace for each Message from its Tenant API
// call to every Attempt, a trace of its own for m003's call, which returned
// m001, and the Batch that handed both Messages off. Each span follows the
// span schema.
func spanRun() (scenario.Observations, []e2e.Span) {
	obs, _ := finalRun()
	at := func(ms int) time.Time { return edgeStart.Add(time.Duration(ms) * time.Millisecond) }
	span := func(trace, id, parent, name string, start int, attrs map[string]string) e2e.Span {
		service := "herald-api"
		if name == "store_deliveries" || name == "attempt" || name == "read_deliveries" || name == "read_attempts" {
			service = "herald-dispatcher"
		}
		s := e2e.Span{
			TraceID: trace, SpanID: id, ParentSpanID: parent, Name: name, ServiceName: service,
			Start: at(start), End: at(start + 10), StatusCode: "Ok",
			Attributes: map[string]string{"herald.tenant_id": tenantID, "herald.error": ""},
		}
		// An Attempt of the original schedule has replay 0. R-53 has every
		// span carry exactly the attributes the span schema gives it, and
		// the schema may or may not list this one yet, so the fixture
		// carries it only when it does. Until the schema lists it, and
		// after, a schema that dropped it by mistake would pass here: the
		// fixture follows the schema, so the span check and the fixture
		// agree. Once it is listed, a later check change writes it as a
		// literal.
		if name == "attempt" && schemaLists(name, "herald.replay") {
			s.Attributes["herald.replay"] = "0"
		}
		for k, v := range attrs {
			s.Attributes[k] = v
		}
		return s
	}
	call := func(trace, id string, start int) e2e.Span {
		return span(trace, id, "", "tenant_api.call", start, map[string]string{
			"rpc.method":     "/herald.tenant.v1.MessageService/CreateMessage",
			"herald.outcome": "OK",
		})
	}
	handoff := func(trace, id, parent string, start int, message string) e2e.Span {
		return span(trace, id, parent, "handoff", start, map[string]string{
			"herald.application_id": applicationID,
			"herald.message_id":     message,
			"herald.batch_size":     "2",
			"herald.delivery_count": "2",
			"herald.outcome":        "handed_off",
		})
	}
	store := func(trace, id, parent string, start int, message string) e2e.Span {
		return span(trace, id, parent, "store_deliveries", start, map[string]string{
			"herald.application_id": applicationID,
			"herald.message_id":     message,
			"herald.batch_size":     "2",
			"herald.delivery_count": "2",
			"herald.outcome":        "stored",
		})
	}
	attempt := func(trace, id, parent string, start int, message, endpoint, deliveryID string, n, status int, outcome, err string) e2e.Span {
		s := span(trace, id, parent, "attempt", start, map[string]string{
			"herald.application_id": applicationID,
			"herald.message_id":     message,
			"herald.endpoint_id":    endpoint,
			"herald.delivery_id":    deliveryID,
			"herald.attempt":        strconv.Itoa(n),
			"herald.status_code":    strconv.Itoa(status),
			"herald.outcome":        outcome,
			"herald.latency_ms":     "35",
			"herald.lateness_ms":    "120",
			"herald.error":          err,
		})
		if err != "" {
			s.StatusCode = "Error"
		}
		return s
	}
	// listCall is the harness's call to list the Deliveries of a Message or
	// the Attempts of a Delivery, and read is the dispatcher's span in it.
	listCall := func(trace, id, method string, start int) e2e.Span {
		return span(trace, id, "", "tenant_api.call", start, map[string]string{
			"rpc.method":     "/herald.tenant.v1.DeliveryService/" + method,
			"herald.outcome": "OK",
		})
	}
	readDeliveries := func(trace, id, parent string, start int, message string) e2e.Span {
		return span(trace, id, parent, "read_deliveries", start, map[string]string{
			"herald.message_id": message,
			"herald.outcome":    "read",
		})
	}
	readAttempts := func(trace, id, parent string, start int, delivery string) e2e.Span {
		return span(trace, id, parent, "read_attempts", start, map[string]string{
			"herald.delivery_id": delivery,
			"herald.outcome":     "read",
		})
	}
	m1, m2 := edgeM1.String(), edgeM2.String()
	ep1, ep2 := edgeEP1.String(), edgeEP2.String()
	const answered500 = "the Endpoint answered 500 Internal Server Error"
	batch := span("tb", "b1", "", "handoff.batch", 400, map[string]string{"herald.batch_size": "2", "herald.outcome": "handed_off"})
	delete(batch.Attributes, "herald.tenant_id")
	batch.Links = []e2e.Link{{TraceID: "t1", SpanID: "h1"}, {TraceID: "t2", SpanID: "h2"}}
	return obs, []e2e.Span{
		call("t1", "c1", 0),
		handoff("t1", "h1", "c1", 400, m1),
		store("t1", "s1", "h1", 420, m1),
		attempt("t1", "a1", "s1", 450, m1, ep1, edgeD11.String(), 1, 200, "succeeded", ""),
		call("t2", "c2", 100),
		handoff("t2", "h2", "c2", 400, m2),
		store("t2", "s2", "h2", 420, m2),
		attempt("t2", "a2", "s2", 450, m2, ep1, edgeD21.String(), 1, 200, "succeeded", ""),
		attempt("t2", "a3", "s2", 450, m2, ep2, edgeD22.String(), 1, 500, "pending", answered500),
		attempt("t2", "a4", "s2", 950, m2, ep2, edgeD22.String(), 2, 500, "pending", answered500),
		attempt("t2", "a5", "s2", 1550, m2, ep2, edgeD22.String(), 3, 200, "succeeded", ""),
		call("t3", "c3", 200),
		batch,
		// The harness lists each Message's Deliveries and each Delivery's
		// Attempts.
		listCall("l1", "lc1", "ListDeliveries", 2000),
		readDeliveries("l1", "lr1", "lc1", 2001, m1),
		listCall("l2", "lc2", "ListDeliveries", 2010),
		readDeliveries("l2", "lr2", "lc2", 2011, m2),
		listCall("l3", "lc3", "ListAttempts", 2020),
		readAttempts("l3", "lr3", "lc3", 2021, edgeD11.String()),
		listCall("l4", "lc4", "ListAttempts", 2030),
		readAttempts("l4", "lr4", "lc4", 2031, edgeD21.String()),
		listCall("l5", "lc5", "ListAttempts", 2040),
		readAttempts("l5", "lr5", "lc5", 2041, edgeD22.String()),
	}
}

func TestCheckSpansPassesARunThatKeepsEveryRule(t *testing.T) {
	t.Parallel()
	obs, spans := spanRun()
	if got := scenario.CheckSpans(obs, spans); len(got) != 0 {
		t.Errorf("CheckSpans = %v, want no violations", got)
	}
}

// TestCheckSpansNamesWhatBroke breaks one rule at a time and checks that
// CheckSpans reports that rule, naming the Message, Delivery or span that
// broke it, and no other.
func TestCheckSpansNamesWhatBroke(t *testing.T) {
	t.Parallel()
	byID := func(spans []e2e.Span, id string) *e2e.Span {
		i := slices.IndexFunc(spans, func(s e2e.Span) bool { return s.SpanID == id })
		return &spans[i]
	}
	unavailable := func(s *e2e.Span) {
		s.StatusCode = "Error"
		s.Attributes["herald.outcome"] = "Unavailable"
		s.Attributes["herald.error"] = "no dispatcher answered"
	}
	tests := []struct {
		name    string
		breakIt func(obs *scenario.Observations, spans []e2e.Span) []e2e.Span
		want    []violation
	}{
		{
			name: "a recorded Attempt with no span",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				return slices.DeleteFunc(spans, func(s e2e.Span) bool { return s.SpanID == "a4" })
			},
			want: []violation{{"trace", "m002"}},
		},
		{
			name: "an Attempt in a trace of its own",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				a := byID(spans, "a1")
				a.TraceID, a.ParentSpanID = "t9", ""
				return spans
			},
			want: []violation{{"trace", "m001"}, {"parent", "attempt span a1"}},
		},
		{
			name: "a Message that was never handed off",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				byID(spans, "h1").Attributes["herald.outcome"] = "failed"
				byID(spans, "h1").Attributes["herald.error"] = "hand off outbox: nats: timeout"
				return spans
			},
			want: []violation{{"trace", "m001"}, {"error", "handoff span h1"}},
		},
		{
			name: "a span whose parent is missing",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				byID(spans, "a1").ParentSpanID = "gone"
				return spans
			},
			want: []violation{{"parent", "attempt span a1"}},
		},
		{
			name: "a root that is neither a Tenant API call nor a Batch",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				byID(spans, "s2").ParentSpanID = ""
				return spans
			},
			want: []violation{{"parent", "store_deliveries span s2"}},
		},
		{
			name: "an error at an Endpoint that always answers",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				a := byID(spans, "a1")
				a.StatusCode = "Error"
				a.Attributes["herald.error"] = "Post: context deadline exceeded"
				return spans
			},
			want: []violation{{"error", "attempt span a1"}},
		},
		{
			name: "an error status without the error attribute",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				byID(spans, "s1").StatusCode = "Error"
				return spans
			},
			want: []violation{{"error", "store_deliveries span s1"}},
		},
		{
			name: "an Endpoint's error of another kind than its behaviour causes",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				a := byID(spans, "a3")
				a.Attributes["herald.status_code"] = "503"
				a.Attributes["herald.error"] = "the Endpoint answered 503 Service Unavailable"
				return spans
			},
			want: []violation{{"error", "attempt span a3"}},
		},
		{
			name: "a fault's error in a phase without the fault",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				a := clone(*byID(spans, "a3"), "a0")
				a.Attributes["herald.outcome"] = "cut_off"
				a.Attributes["herald.status_code"] = "0"
				a.Attributes["herald.error"] = "Post: context canceled"
				return append(spans, a)
			},
			want: []violation{{"error", "attempt span a0"}},
		},
		{
			name: "a refusal the scenario didn't ask for",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				c := byID(spans, "c3")
				c.StatusCode = "Error"
				c.Attributes["herald.outcome"] = "FailedPrecondition"
				c.Attributes["herald.error"] = "Idempotency-Key was used for a different request in the last 24 hours"
				return spans
			},
			want: []violation{{"error", "tenant_api.call span c3"}},
		},
		{
			name: "a refused call, when the scenario's refusal is for another reason",
			breakIt: func(obs *scenario.Observations, spans []e2e.Span) []e2e.Span {
				m := scenario.Message{Name: "m004", Application: "app-1", EventType: "not an event type", Payload: `{"message":"m004"}`}
				obs.Scenario.Phases[0].Messages = append(obs.Scenario.Phases[0].Messages, m)
				obs.Sent["m004"] = scenario.Sent{Status: 400}
				c := byID(spans, "c3")
				c.StatusCode = "Error"
				c.Attributes["herald.outcome"] = "FailedPrecondition"
				c.Attributes["herald.error"] = "Idempotency-Key was used for a different request in the last 24 hours"
				return spans
			},
			want: []violation{{"error", "tenant_api.call span c3"}},
		},
		{
			name: "an error without an error status",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				byID(spans, "a3").StatusCode = "Ok"
				return spans
			},
			want: []violation{{"error", "attempt span a3"}},
		},
		{
			name: "an Endpoint's error on an Attempt that succeeded",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				byID(spans, "a3").Attributes["herald.outcome"] = "succeeded"
				return spans
			},
			want: []violation{{"error", "attempt span a3"}},
		},
		{
			name: "an error with no status code at an Endpoint that gives no response",
			breakIt: func(obs *scenario.Observations, spans []e2e.Span) []e2e.Span {
				obs.Scenario.Applications[0].Endpoints[1].Behaviour = scenario.TimeOut
				for _, id := range []string{"a3", "a4"} {
					byID(spans, id).Attributes["herald.status_code"] = "0"
				}
				delete(byID(spans, "a3").Attributes, "herald.status_code")
				return spans
			},
			want: []violation{{"schema", "attempt span a3"}, {"error", "attempt span a3"}},
		},
		{
			name: "a refusal of another call, when the scenario asks for a refused Message",
			breakIt: func(obs *scenario.Observations, spans []e2e.Span) []e2e.Span {
				m := scenario.Message{Name: "m004", Application: "app-1", EventType: "invoice.paid", IdempotencyKey: "key-m001", Payload: `{"message":"m004"}`}
				obs.Scenario.Phases[0].Messages = append(obs.Scenario.Phases[0].Messages, m)
				obs.Sent["m004"] = scenario.Sent{Status: 422}
				c := byID(spans, "c3")
				c.StatusCode = "Error"
				c.Attributes["rpc.method"] = "/herald.tenant.v1.EndpointService/CreateEndpoint"
				c.Attributes["herald.outcome"] = "FailedPrecondition"
				c.Attributes["herald.error"] = "refused"
				return spans
			},
			want: []violation{{"error", "tenant_api.call span c3"}},
		},
		{
			name: "a list Deliveries call with no read span",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				return slices.DeleteFunc(spans, func(s e2e.Span) bool { return s.SpanID == "lr1" })
			},
			want: []violation{{"trace", "m001"}, {"trace", "tenant_api.call span lc1"}},
		},
		{
			name: "a list Attempts call with no read span",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				return slices.DeleteFunc(spans, func(s e2e.Span) bool { return s.SpanID == "lr5" })
			},
			want: []violation{{"trace", "m002"}, {"trace", "tenant_api.call span lc5"}},
		},
		{
			name: "a read span that is a child of the other kind of call",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				byID(spans, "lr3").Name = "read_deliveries"
				return spans
			},
			want: []violation{{"trace", "m001"}, {"trace", "tenant_api.call span lc3"}, {"schema", "read_deliveries span lr3"}},
		},
		{
			name: "no call that lists a Message's Deliveries",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				return slices.DeleteFunc(spans, func(s e2e.Span) bool { return s.TraceID == "l2" })
			},
			want: []violation{{"trace", "m002"}},
		},
		{
			name: "no call that lists a Delivery's Attempts",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				return slices.DeleteFunc(spans, func(s e2e.Span) bool { return s.TraceID == "l4" })
			},
			want: []violation{{"trace", "m002"}},
		},
		{
			name: "a list call the dispatchers couldn't answer, in a phase without a restart",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				failed := clone(*byID(spans, "lc1"), "lc9")
				failed.TraceID = "l9"
				unavailable(&failed)
				return append(spans, failed)
			},
			want: []violation{{"error", "tenant_api.call span lc9"}},
		},
		{
			name: "a stalled handoff",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				byID(spans, "h1").Start = byID(spans, "c1").End.Add(2500 * time.Millisecond)
				return spans
			},
			want: []violation{{"lag", "m001"}},
		},
		{
			name: "a late Attempt",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				byID(spans, "a4").Attributes["herald.lateness_ms"] = "2500"
				return spans
			},
			want: []violation{{"lateness", "m002 to app-1/ep-2"}},
		},
		{
			name: "an Attempt span without its lateness",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				delete(byID(spans, "a4").Attributes, "herald.lateness_ms")
				return spans
			},
			want: []violation{{"schema", "attempt span a4"}, {"lateness", "m002 to app-1/ep-2"}},
		},
		{
			name: "an attribute the schema doesn't give the span",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				byID(spans, "a1").Attributes["herald.endpoint_url"] = "http://host.docker.internal:50001/endpoints/1"
				return spans
			},
			want: []violation{{"schema", "attempt span a1"}},
		},
		{
			name: "an attribute of another type",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				byID(spans, "a1").Attributes["herald.latency_ms"] = "35ms"
				return spans
			},
			want: []violation{{"schema", "attempt span a1"}},
		},
		{
			name: "an outcome the span doesn't take",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				byID(spans, "c3").Attributes["herald.outcome"] = "ok"
				return spans
			},
			want: []violation{{"schema", "tenant_api.call span c3"}},
		},
		{
			name: "a parent the span may not have",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				byID(spans, "a1").ParentSpanID = "h1"
				return spans
			},
			want: []violation{{"schema", "attempt span a1"}},
		},
		{
			name: "a span from another service",
			breakIt: func(_ *scenario.Observations, spans []e2e.Span) []e2e.Span {
				byID(spans, "s1").ServiceName = "herald-api"
				return spans
			},
			want: []violation{{"schema", "store_deliveries span s1"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			obs, spans := spanRun()
			spans = tt.breakIt(&obs, spans)
			got := violations(scenario.CheckSpans(obs, spans))
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("violations (-want +got):\n%s", diff)
			}
		})
	}
}

// TestCheckSpansAllowsTheRefusalTheScenarioAsksFor checks that the Tenant
// API's refusal of a Message sent again with an Idempotency-Key and another
// request is no unexpected error.
func TestCheckSpansAllowsTheRefusalTheScenarioAsksFor(t *testing.T) {
	t.Parallel()
	obs, spans := spanRun()
	m := scenario.Message{Name: "m004", Application: "app-1", EventType: "invoice.paid", IdempotencyKey: "key-m001", Payload: `{"message":"m004"}`}
	obs.Scenario.Phases[0].Messages = append(obs.Scenario.Phases[0].Messages, m)
	obs.Sent["m004"] = scenario.Sent{Status: 422}
	refused := clone(spans[slices.IndexFunc(spans, func(s e2e.Span) bool { return s.SpanID == "c3" })], "c4")
	refused.TraceID = "t4"
	refused.StatusCode = "Error"
	refused.Attributes["herald.outcome"] = "FailedPrecondition"
	refused.Attributes["herald.error"] = "Idempotency-Key was used for a different request in the last 24 hours"
	if got := scenario.CheckSpans(obs, append(spans, refused)); len(got) != 0 {
		t.Errorf("CheckSpans = %v, want no violations", got)
	}
}

// TestCheckSpansDoesNotReadErrorText checks that an error the scenario
// causes is expected whatever words it uses: R-75 tells causes apart by
// outcome and status code, and leaves the words to the build.
func TestCheckSpansDoesNotReadErrorText(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		behaviour scenario.Behaviour
	}{
		{"an Endpoint that doesn't answer in time", scenario.TimeOut},
		{"an Endpoint that resets the connection", scenario.Reset},
		{"an Endpoint that answers with something that isn't HTTP", scenario.Malformed},
		{"an Endpoint with an untrusted certificate", scenario.TLSError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			obs, spans := spanRun()
			obs.Scenario.Applications[0].Endpoints[1].Behaviour = tt.behaviour
			for i := range spans {
				if spans[i].SpanID == "a3" || spans[i].SpanID == "a4" {
					spans[i].Attributes["herald.status_code"] = "0"
					spans[i].Attributes["herald.error"] = "no response: something went wrong"
				}
			}
			if got := scenario.CheckSpans(obs, spans); len(got) != 0 {
				t.Errorf("CheckSpans = %v, want no violations", got)
			}
		})
	}
	t.Run("a refusal of an Idempotency-Key used with another request", func(t *testing.T) {
		t.Parallel()
		obs, spans := spanRun()
		m := scenario.Message{Name: "m004", Application: "app-1", EventType: "invoice.paid", IdempotencyKey: "key-m001", Payload: `{"message":"m004"}`}
		obs.Scenario.Phases[0].Messages = append(obs.Scenario.Phases[0].Messages, m)
		obs.Sent["m004"] = scenario.Sent{Status: 422}
		refused := clone(spans[slices.IndexFunc(spans, func(s e2e.Span) bool { return s.SpanID == "c3" })], "c4")
		refused.TraceID = "t4"
		refused.StatusCode = "Error"
		refused.Attributes["herald.outcome"] = "FailedPrecondition"
		refused.Attributes["herald.error"] = "this key belongs to another request"
		if got := scenario.CheckSpans(obs, append(spans, refused)); len(got) != 0 {
			t.Errorf("CheckSpans = %v, want no violations", got)
		}
	})
}

// TestCheckSpansLeavesTheEdgeToCheckEdge checks that an Attempt CheckEdge
// reports, at an Endpoint the scenario didn't create, isn't reported again
// with the spans.
func TestCheckSpansLeavesTheEdgeToCheckEdge(t *testing.T) {
	t.Parallel()
	obs, spans := spanRun()
	obs.Attempts = append(obs.Attempts, endpointtest.Attempt{EndpointURL: "http://host.docker.internal:50001/endpoints/9", ReceivedAt: edgeStart})
	if got := scenario.CheckSpans(obs, spans); len(got) != 0 {
		t.Errorf("CheckSpans = %v, want no violations", got)
	}
}

// TestCheckSpansAllowsWhatAFaultCauses adds to spanRun the errors and
// delays each fault causes, and checks that they are allowed under that
// fault and not without one.
func TestCheckSpansAllowsWhatAFaultCauses(t *testing.T) {
	t.Parallel()
	byID := func(spans []e2e.Span, id string) *e2e.Span {
		i := slices.IndexFunc(spans, func(s e2e.Span) bool { return s.SpanID == id })
		return &spans[i]
	}
	failed := func(spans []e2e.Span, id, err string) {
		s := byID(spans, id)
		s.StatusCode = "Error"
		s.Attributes["herald.outcome"] = "failed"
		s.Attributes["herald.error"] = err
	}
	tests := []struct {
		fault  scenario.Fault
		causes func(spans []e2e.Span) []e2e.Span
	}{
		{
			// The relay's first round fails and the next hands both
			// Messages off, 5 s later.
			fault: scenario.NATSPaused,
			causes: func(spans []e2e.Span) []e2e.Span {
				spans = append(spans, clone(*byID(spans, "h1"), "h0"))
				failed(spans, "h0", "hand off outbox: nats: timeout")
				byID(spans, "h1").Start = byID(spans, "c1").End.Add(5 * time.Second)
				return spans
			},
		},
		{
			// A dispatcher couldn't record an Attempt in time, and made it
			// again 2 s late.
			fault: scenario.PostgresSlowed,
			causes: func(spans []e2e.Span) []e2e.Span {
				a := clone(*byID(spans, "a1"), "a0")
				a.StatusCode = "Error"
				a.Attributes["herald.outcome"] = "not_recorded"
				a.Attributes["herald.error"] = "record attempt: context deadline exceeded"
				byID(spans, "a1").Attributes["herald.lateness_ms"] = "2000"
				return append(spans, a)
			},
		},
		{
			// A dispatcher recorded an Attempt, but its commit timed out, so
			// it couldn't tell.
			fault: scenario.PostgresSlowed,
			causes: func(spans []e2e.Span) []e2e.Span {
				a := byID(spans, "a1")
				a.StatusCode = "Error"
				a.Attributes["herald.outcome"] = "not_recorded"
				a.Attributes["herald.error"] = "record attempt: timeout: context deadline exceeded"
				return spans
			},
		},
		{
			// Shutdown cut an Attempt off.
			fault: scenario.DispatcherRestarted,
			causes: func(spans []e2e.Span) []e2e.Span {
				a := clone(*byID(spans, "a1"), "a0")
				a.StatusCode = "Error"
				a.Attributes["herald.outcome"] = "cut_off"
				a.Attributes["herald.status_code"] = "0"
				a.Attributes["herald.error"] = "Post: context canceled"
				byID(spans, "a1").Attributes["herald.lateness_ms"] = "6000"
				return append(spans, a)
			},
		},
	}
	for _, tt := range tests {
		t.Run(string(tt.fault), func(t *testing.T) {
			t.Parallel()
			obs, spans := spanRun()
			spans = tt.causes(spans)
			if got := scenario.CheckSpans(obs, spans); len(got) == 0 {
				t.Error("without the fault: CheckSpans = no violations, want some")
			}
			obs.Scenario.Phases[0].Fault = tt.fault
			if got := scenario.CheckSpans(obs, spans); len(got) != 0 {
				t.Errorf("under the fault: CheckSpans = %v, want no violations", got)
			}
		})
	}
}

// clone returns a copy of s with its own attributes and the given ID.
func clone(s e2e.Span, id string) e2e.Span {
	attrs := make(map[string]string, len(s.Attributes))
	for k, v := range s.Attributes {
		attrs[k] = v
	}
	s.SpanID, s.Attributes = id, attrs
	return s
}

// TestCheckSpansFailsOnNothingToCheck checks that every rule fails on a run
// with no spans, rather than passing on nothing.
func TestCheckSpansFailsOnNothingToCheck(t *testing.T) {
	t.Parallel()
	obs, _ := spanRun()
	got := map[string]bool{}
	for _, v := range scenario.CheckSpans(obs, nil) {
		got[v.Rule] = true
	}
	for _, rule := range []string{"trace", "parent", "schema", "error", "lag", "lateness"} {
		if !got[rule] {
			t.Errorf("no violation of %q on a run with no spans", rule)
		}
	}
}

// TestCheckSpansExcusesUnavailableListCallsOnlyInARestartPhase checks that
// a list call a restarting dispatcher couldn't answer is no unexpected
// error while the phase that restarts it runs, and is one after it.
func TestCheckSpansExcusesUnavailableListCallsOnlyInARestartPhase(t *testing.T) {
	t.Parallel()
	phaseStart := edgeStart
	phaseEnd := edgeStart.Add(5 * time.Second)
	tests := []struct {
		name string
		at   time.Duration
		want []violation
	}{
		{"during the phase", 3 * time.Second, nil},
		{"after the phase", 6 * time.Second, []violation{{"error", "tenant_api.call span lc9"}}},
		{"before the phase", -time.Second, []violation{{"error", "tenant_api.call span lc9"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			obs, spans := spanRun()
			obs.Scenario.Phases[0].Fault = scenario.DispatcherRestarted
			obs.Scenario.Phases[0].HeldEndpoint = "app-1/ep-2"
			obs.PhaseWindows = []scenario.Window{{Start: phaseStart, End: phaseEnd}}
			failed := clone(spans[slices.IndexFunc(spans, func(s e2e.Span) bool { return s.SpanID == "lc1" })], "lc9")
			failed.TraceID = "l9"
			failed.Start, failed.End = edgeStart.Add(tt.at), edgeStart.Add(tt.at+10*time.Millisecond)
			failed.StatusCode = "Error"
			failed.Attributes["herald.outcome"] = "Unavailable"
			failed.Attributes["herald.error"] = "no dispatcher answered"
			got := violations(scenario.CheckSpans(obs, append(spans, failed)))
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("violations (-want +got):\n%s", diff)
			}
		})
	}
}

// TestCheckSpansExcusesAFailedReadOnlyInARestartPhase checks that a
// dispatcher that answers a list call that it couldn't read (R-129) leaves
// no unexpected error in the phase that restarts it, and one outside it.
func TestCheckSpansExcusesAFailedReadOnlyInARestartPhase(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{true, false} {
		t.Run(fmt.Sprintf("restart phase: %v", restart), func(t *testing.T) {
			t.Parallel()
			obs, spans := spanRun()
			if restart {
				obs.Scenario.Phases[0].Fault = scenario.DispatcherRestarted
				obs.Scenario.Phases[0].HeldEndpoint = "app-1/ep-2"
			}
			obs.PhaseWindows = []scenario.Window{{Start: edgeStart, End: edgeStart.Add(5 * time.Second)}}
			call := clone(spans[slices.IndexFunc(spans, func(s e2e.Span) bool { return s.SpanID == "lc1" })], "lc9")
			call.TraceID, call.StatusCode = "l9", "Error"
			call.Attributes["herald.outcome"] = "Unavailable"
			call.Attributes["herald.error"] = "no dispatcher answered"
			read := clone(spans[slices.IndexFunc(spans, func(s e2e.Span) bool { return s.SpanID == "lr1" })], "lr9")
			read.TraceID, read.ParentSpanID, read.StatusCode = "l9", "lc9", "Error"
			read.Attributes["herald.outcome"] = "failed"
			read.Attributes["herald.error"] = "read deliveries: shutting down"
			var want []violation
			if !restart {
				want = []violation{{"error", "read_deliveries span lr9"}, {"error", "tenant_api.call span lc9"}}
			}
			got := violations(scenario.CheckSpans(obs, append(spans, call, read)))
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("violations (-want +got):\n%s", diff)
			}
		})
	}
}

// schemaLists reports whether the span schema lists the attribute for the
// span.
func schemaLists(span, attribute string) bool {
	schema, err := spanschema.Load()
	if err != nil {
		panic(err) // The spec is embedded: it can't fail to load.
	}
	return slices.Contains(schema.Spans[span].Attributes, attribute)
}
