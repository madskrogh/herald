package tenantapi_test

import (
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/google/go-cmp/cmp"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/testing/protocmp"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/madskrogh/herald/internal/delivery"
	"github.com/madskrogh/herald/internal/deliveryread"
	tenantv1 "github.com/madskrogh/herald/internal/gen/herald/tenant/v1"
	"github.com/madskrogh/herald/internal/outbox"
	"github.com/madskrogh/herald/internal/pgtest"
)

func listDeliveries(messageID string, pageSize int32, pageToken string) call {
	return call{
		grpcMethod: "/herald.tenant.v1.DeliveryService/ListDeliveries",
		req:        &tenantv1.ListDeliveriesRequest{MessageId: messageID, PageSize: pageSize, PageToken: pageToken},
		httpMethod: http.MethodGet,
		path:       "/v1/messages/" + messageID + "/deliveries?" + pageQuery(pageSize, pageToken),
	}
}

func listAttempts(deliveryID string, pageSize int32, pageToken string) call {
	return call{
		grpcMethod: "/herald.tenant.v1.DeliveryService/ListAttempts",
		req:        &tenantv1.ListAttemptsRequest{DeliveryId: deliveryID, PageSize: pageSize, PageToken: pageToken},
		httpMethod: http.MethodGet,
		path:       "/v1/deliveries/" + deliveryID + "/attempts?" + pageQuery(pageSize, pageToken),
	}
}

// dispatcher is a herald-dispatcher's side of the handoff and of the reads:
// its intake, its reader and its database, on the API's NATS subjects.
type dispatcher struct {
	store *delivery.Store
}

// startDispatcher starts the dispatcher's code that takes a Batch and answers
// reads, as herald-dispatcher runs it, on the API's subjects.
func (a *api) startDispatcher(t *testing.T) *dispatcher {
	t.Helper()
	dbURL := pgtest.NewDatabase(t)
	if err := delivery.Migrate(t.Context(), dbURL, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("delivery.Migrate: %v", err)
	}
	pool, err := pgxpool.New(t.Context(), dbURL)
	if err != nil {
		t.Fatalf("connect to the delivery database: %v", err)
	}
	t.Cleanup(pool.Close)
	store := delivery.NewStore(pool)
	intake := delivery.NewIntake(store, time.Now, a.spans.Provider, slog.New(slog.DiscardHandler))
	sub, err := intake.Subscribe(t.Context(), a.nc, a.handoffSubject, deliveryread.QueueGroup)
	if err != nil {
		t.Fatalf("intake.Subscribe: %v", err)
	}
	t.Cleanup(func() { _ = sub.Unsubscribe() })
	reader := delivery.NewReader(store, a.spans.Provider, slog.New(slog.DiscardHandler))
	subs, err := reader.Subscribe(t.Context(), a.nc, a.readSubjects, deliveryread.QueueGroup)
	if err != nil {
		t.Fatalf("reader.Subscribe: %v", err)
	}
	t.Cleanup(func() {
		for _, sub := range subs {
			_ = sub.Unsubscribe()
		}
	})
	replayer := delivery.NewReplayer(store, time.Now, a.spans.Provider, slog.New(slog.DiscardHandler))
	replaySub, err := replayer.Subscribe(t.Context(), a.nc, a.replaySubject, deliveryread.QueueGroup)
	if err != nil {
		t.Fatalf("replayer.Subscribe: %v", err)
	}
	t.Cleanup(func() { _ = replaySub.Unsubscribe() })
	return &dispatcher{store: store}
}

// relay hands off the Outbox's Messages to the dispatcher, as the relay does.
func (a *api) relay(t *testing.T) {
	t.Helper()
	relay := outbox.NewRelay(a.store, a.nc, outbox.Config{Subject: a.handoffSubject, TracerProvider: a.spans.Provider}, slog.New(slog.DiscardHandler))
	if _, _, err := relay.RunOnce(t.Context(), time.Now()); err != nil {
		t.Fatalf("relay.RunOnce: %v", err)
	}
}

// finish records an Attempt for the Delivery with the given ID, as a worker
// does, and moves the Delivery on to outcome.
func (d *dispatcher) finish(t *testing.T, deliveryID string, attempt delivery.Attempt, outcome delivery.Outcome) {
	t.Helper()
	leases, err := d.store.Claim(t.Context(), time.Now().Add(24*time.Hour), 100)
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	recorded := false
	for _, l := range leases {
		if l.Delivery.ID.String() != deliveryID {
			// Not this Delivery's: give it back, due now.
			if err := d.store.Release(t.Context(), l, time.Now()); err != nil {
				t.Fatalf("Release: %v", err)
			}
			continue
		}
		if err := d.store.Record(t.Context(), l, attempt, outcome); err != nil {
			t.Fatalf("Record: %v", err)
		}
		recorded = true
	}
	if !recorded {
		t.Fatalf("Delivery %s wasn't claimable", deliveryID)
	}
}

// sendMessage creates an Application with two Endpoints and a Message to
// them, for the Tenant with the key, and returns the Message's ID.
func sendMessage(t *testing.T, a *api, key string) string {
	t.Helper()
	var application tenantv1.CreateApplicationResponse
	setup.mustInvoke(t, a, key, createApplication("Customer A"), &application)
	applicationID := application.GetApplication().GetId()
	setup.mustInvoke(t, a, key, createEndpoint(applicationID, "https://example.com/a", nil), nil)
	setup.mustInvoke(t, a, key, createEndpoint(applicationID, "https://example.com/b", nil), nil)
	var created tenantv1.CreateMessageResponse
	setup.mustInvoke(t, a, key, createMessage(applicationID, "invoice.paid", `{"invoice": 42}`, ""), &created)
	return created.GetMessage().GetId()
}

// TestListDeliveries lists a Message's Deliveries as they go from the
// Outbox to pending to their final states (R-126).
func TestListDeliveries(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	a := newAPI(t)
	d := a.startDispatcher(t)
	key := a.newTenant(t, "Acme")
	messageID := sendMessage(t, a, key)

	for _, tr := range transports {
		t.Run(tr.name+"/in the Outbox", func(t *testing.T) {
			// The Message is in the Outbox until the relay runs below. These
			// subtests don't call t.Parallel, so they finish before it runs.
			var got tenantv1.ListDeliveriesResponse
			tr.mustInvoke(t, a, key, listDeliveries(messageID, 0, ""), &got)
			if diff := cmp.Diff(&tenantv1.ListDeliveriesResponse{}, &got, protocmp.Transform()); diff != "" {
				t.Errorf("Deliveries of a Message in the Outbox (-want +got):\n%s", diff)
			}
		})
	}
	a.relay(t)

	var first tenantv1.ListDeliveriesResponse
	setup.mustInvoke(t, a, key, listDeliveries(messageID, 0, ""), &first)
	deliveries := first.GetDeliveries()
	if len(deliveries) != 2 {
		t.Fatalf("Deliveries after handoff = %v, want 2", deliveries)
	}
	if deliveries[0].GetId() >= deliveries[1].GetId() {
		t.Errorf("Deliveries not in ascending ID order: %s, %s", deliveries[0].GetId(), deliveries[1].GetId())
	}
	for _, got := range deliveries {
		want := &tenantv1.Delivery{Id: got.GetId(), MessageId: messageID, EndpointId: got.GetEndpointId(), State: "pending"}
		if diff := cmp.Diff(want, got, protocmp.Transform()); diff != "" {
			t.Errorf("Delivery (-want +got):\n%s", diff)
		}
	}
	d.finish(t, deliveries[0].GetId(), delivery.Attempt{StartedAt: time.Now(), StatusCode: 200}, delivery.Succeeded())
	d.finish(t, deliveries[1].GetId(), delivery.Attempt{StartedAt: time.Now(), StatusCode: 500}, delivery.Failed())

	for _, tr := range transports {
		t.Run(tr.name, func(t *testing.T) {
			t.Parallel()
			var got tenantv1.ListDeliveriesResponse
			tr.mustInvoke(t, a, key, listDeliveries(messageID, 0, ""), &got)
			var states []string
			for _, d := range got.GetDeliveries() {
				states = append(states, d.GetState())
			}
			if diff := cmp.Diff([]string{"succeeded", "failed"}, states); diff != "" {
				t.Errorf("states (-want +got):\n%s", diff)
			}

			// R-24: pages.
			var page1, page2 tenantv1.ListDeliveriesResponse
			tr.mustInvoke(t, a, key, listDeliveries(messageID, 1, ""), &page1)
			if len(page1.GetDeliveries()) != 1 || page1.GetNextPageToken() == "" || page1.GetDeliveries()[0].GetId() != deliveries[0].GetId() {
				t.Fatalf("first page = %v, want Delivery %s and a next_page_token", &page1, deliveries[0].GetId())
			}
			tr.mustInvoke(t, a, key, listDeliveries(messageID, 1, page1.GetNextPageToken()), &page2)
			if len(page2.GetDeliveries()) != 1 || page2.GetNextPageToken() != "" || page2.GetDeliveries()[0].GetId() != deliveries[1].GetId() {
				t.Errorf("second page = %v, want Delivery %s and no next_page_token", &page2, deliveries[1].GetId())
			}

			// R-63.
			for _, c := range []call{listDeliveries(messageID, -1, ""), listDeliveries(messageID, 10, "not-a-token")} {
				if code := tr.invoke(t, a, "Bearer "+key, c, nil); code != codes.InvalidArgument {
					t.Errorf("%s: code = %s, want InvalidArgument", c.path, code)
				}
			}
		})
	}
}

// TestListDeliveriesStatesOverREST checks that over REST the state is the
// lowercase string (R-126), in the body as JSON.
func TestListDeliveriesStatesOverREST(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	a := newAPI(t)
	a.startDispatcher(t)
	key := a.newTenant(t, "Acme")
	messageID := sendMessage(t, a, key)
	a.relay(t)

	code, body := doREST(t, a, "Bearer "+key, listDeliveries(messageID, 0, ""))
	if code != codes.OK {
		t.Fatalf("code = %s, want OK", code)
	}
	if got := string(body); !strings.Contains(got, `"state":"pending"`) && !strings.Contains(got, `"state": "pending"`) {
		t.Errorf("REST body = %s, want state as the string pending", got)
	}
}

// TestListAttempts lists a Delivery's Attempts: a failure, then a success
// (R-127), with the response body as text (R-128).
func TestListAttempts(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	a := newAPI(t)
	d := a.startDispatcher(t)
	key := a.newTenant(t, "Acme")
	messageID := sendMessage(t, a, key)
	a.relay(t)
	var deliveries tenantv1.ListDeliveriesResponse
	setup.mustInvoke(t, a, key, listDeliveries(messageID, 0, ""), &deliveries)
	deliveryID := deliveries.GetDeliveries()[0].GetId()

	start := time.Now().Truncate(time.Millisecond)
	body := []byte("a\xffb")
	d.finish(t, deliveryID, delivery.Attempt{StartedAt: start, StatusCode: 500, Latency: 120 * time.Millisecond, ResponseBody: body}, delivery.RetryAt(time.Now()))
	d.finish(t, deliveryID, delivery.Attempt{StartedAt: start.Add(time.Minute), Error: "connection refused"}, delivery.Succeeded())

	want := []*tenantv1.Attempt{
		{Number: 1, StartedAt: timestamppb.New(start), StatusCode: 500, LatencyMs: 120, ResponseBody: "a�b"},
		{Number: 2, StartedAt: timestamppb.New(start.Add(time.Minute)), Error: "connection refused"},
	}
	for _, tr := range transports {
		t.Run(tr.name, func(t *testing.T) {
			t.Parallel()
			var got tenantv1.ListAttemptsResponse
			tr.mustInvoke(t, a, key, listAttempts(deliveryID, 0, ""), &got)
			if diff := cmp.Diff(want, got.GetAttempts(), protocmp.Transform()); diff != "" {
				t.Errorf("Attempts (-want +got):\n%s", diff)
			}

			var page1, page2 tenantv1.ListAttemptsResponse
			tr.mustInvoke(t, a, key, listAttempts(deliveryID, 1, ""), &page1)
			if diff := cmp.Diff(want[:1], page1.GetAttempts(), protocmp.Transform()); diff != "" || page1.GetNextPageToken() == "" {
				t.Errorf("first page (-want +got):\n%s\nnext_page_token = %q", diff, page1.GetNextPageToken())
			}
			tr.mustInvoke(t, a, key, listAttempts(deliveryID, 1, page1.GetNextPageToken()), &page2)
			if diff := cmp.Diff(want[1:], page2.GetAttempts(), protocmp.Transform()); diff != "" || page2.GetNextPageToken() != "" {
				t.Errorf("second page (-want +got):\n%s\nnext_page_token = %q", diff, page2.GetNextPageToken())
			}

			// R-63.
			for _, c := range []call{listAttempts(deliveryID, -1, ""), listAttempts(deliveryID, 10, "not-a-token")} {
				if code := tr.invoke(t, a, "Bearer "+key, c, nil); code != codes.InvalidArgument {
					t.Errorf("%s: code = %s, want InvalidArgument", c.path, code)
				}
			}
		})
	}
}

// TestResponseBodyKeepsValidText checks R-128's other half: valid UTF-8,
// multi-byte characters included, comes back unchanged.
func TestResponseBodyKeepsValidText(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	tests := []struct{ name, kept, want string }{
		{"JSON", `{"error": "limit"}`, `{"error": "limit"}`},
		{"multi-byte", "café ☃", "café ☃"},
		{"cut in a character", "caf\xc3", "caf�"},
		{"invalid byte between", "a\xffb", "a�b"},
		{"empty", "", ""},
	}
	a := newAPI(t)
	d := a.startDispatcher(t)
	key := a.newTenant(t, "Acme")
	messageID := sendMessage(t, a, key)
	a.relay(t)
	var deliveries tenantv1.ListDeliveriesResponse
	setup.mustInvoke(t, a, key, listDeliveries(messageID, 0, ""), &deliveries)
	ids := []string{deliveries.GetDeliveries()[0].GetId(), deliveries.GetDeliveries()[1].GetId()}
	// One Delivery per two cases would be slow to set up; one Delivery takes
	// every case as an Attempt of its own, each failing but the last.
	for i, tt := range tests {
		outcome := delivery.RetryAt(time.Now())
		if i == len(tests)-1 {
			outcome = delivery.Failed()
		}
		d.finish(t, ids[0], delivery.Attempt{StartedAt: time.Now(), StatusCode: 500, ResponseBody: []byte(tt.kept)}, outcome)
	}
	var got tenantv1.ListAttemptsResponse
	setup.mustInvoke(t, a, key, listAttempts(ids[0], 0, ""), &got)
	if len(got.GetAttempts()) != len(tests) {
		t.Fatalf("%d Attempts, want %d", len(got.GetAttempts()), len(tests))
	}
	for i, tt := range tests {
		if g := got.GetAttempts()[i].GetResponseBody(); g != tt.want {
			t.Errorf("%s: response_body = %q, want %q", tt.name, g, tt.want)
		}
	}
}

// TestDeliveryCallsFailWithoutADispatcher checks R-129: with none running,
// both calls are Unavailable, over REST 503, and the Message calls work.
func TestDeliveryCallsFailWithoutADispatcher(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	a := newAPI(t)
	key := a.newTenant(t, "Acme")
	other := a.newTenant(t, "Globex")
	messageID := sendMessage(t, a, key)
	deliveryID, _ := a.ingestDelivery(t, key)

	for _, tr := range transports {
		t.Run(tr.name, func(t *testing.T) {
			t.Parallel()
			calls := []call{listDeliveries(messageID, 0, ""), listAttempts(deliveryID, 0, "")}
			for _, c := range calls {
				if code := tr.invoke(t, a, "Bearer "+key, c, nil); code != codes.Unavailable {
					t.Errorf("%s: code = %s, want Unavailable", c.grpcMethod, code)
				}
			}
			tr.mustInvoke(t, a, key, getMessage(messageID), nil)
			// R-23 first: a Message of another Tenant doesn't exist, as far
			// as this Tenant can tell.
			if code := tr.invoke(t, a, "Bearer "+other, listDeliveries(messageID, 0, ""), nil); code != codes.NotFound {
				t.Errorf("another Tenant's Message: code = %s, want NotFound", code)
			}
			if code := tr.invoke(t, a, "Bearer "+other, listAttempts(deliveryID, 0, ""), nil); code != codes.NotFound {
				t.Errorf("another Tenant's Delivery: code = %s, want NotFound", code)
			}
		})
	}
}

// TestDeliveriesOfOtherTenantsAreNotFound checks R-23 for the Delivery
// calls, with a positive control for each: the owner's call succeeds.
func TestDeliveriesOfOtherTenantsAreNotFound(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	a := newAPI(t)
	a.startDispatcher(t)
	owner := a.newTenant(t, "Acme")
	other := a.newTenant(t, "Globex")
	messageID := sendMessage(t, a, owner)
	a.relay(t)
	var deliveries tenantv1.ListDeliveriesResponse
	setup.mustInvoke(t, a, owner, listDeliveries(messageID, 0, ""), &deliveries)
	deliveryID := deliveries.GetDeliveries()[0].GetId()

	for _, tr := range transports {
		for _, c := range []call{listDeliveries(messageID, 0, ""), listAttempts(deliveryID, 0, "")} {
			t.Run(tr.name+"/"+c.grpcMethod, func(t *testing.T) {
				t.Parallel()
				if code := tr.invoke(t, a, "Bearer "+other, c, nil); code != codes.NotFound {
					t.Errorf("another Tenant's call: code = %s, want NotFound", code)
				}
				tr.mustInvoke(t, a, owner, c, nil)
			})
		}
		t.Run(tr.name+"/nothing stored", func(t *testing.T) {
			t.Parallel()
			missing := uuid.NewV7().String()
			for _, c := range []call{listDeliveries(missing, 0, ""), listAttempts(missing, 0, "")} {
				if code := tr.invoke(t, a, "Bearer "+owner, c, nil); code != codes.NotFound {
					t.Errorf("%s of an ID that doesn't exist: code = %s, want NotFound", c.grpcMethod, code)
				}
			}
		})
	}
}

// TestDeliveryCallsJoinTheCallsTrace checks R-130: the dispatcher's read
// span is a child of the call's span, and the call's trace is its own.
func TestDeliveryCallsJoinTheCallsTrace(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	a := newAPI(t)
	a.startDispatcher(t)
	key := a.newTenant(t, "Acme")
	messageID := sendMessage(t, a, key)
	a.relay(t)
	var deliveries tenantv1.ListDeliveriesResponse
	setup.mustInvoke(t, a, key, listDeliveries(messageID, 0, ""), &deliveries)
	setup.mustInvoke(t, a, key, listAttempts(deliveries.GetDeliveries()[0].GetId(), 0, ""), nil)

	for _, tt := range []struct{ method, read string }{
		{"/herald.tenant.v1.DeliveryService/ListDeliveries", "read_deliveries"},
		{"/herald.tenant.v1.DeliveryService/ListAttempts", "read_attempts"},
	} {
		var calls []string
		for _, s := range a.spans.Named("tenant_api.call") {
			if s.Attributes["rpc.method"] == tt.method {
				calls = append(calls, s.Context.SpanID().String())
			}
		}
		reads := a.spans.Named(tt.read)
		if len(calls) == 0 || len(reads) == 0 {
			t.Fatalf("%s: %d call spans, %d %s spans, want at least one of each", tt.method, len(calls), len(reads), tt.read)
		}
		last := reads[len(reads)-1]
		if got := last.Parent.SpanID().String(); got != calls[len(calls)-1] {
			t.Errorf("%s span's parent = %s, want the call's span %s", tt.read, got, calls[len(calls)-1])
		}
	}
}
