package outbox_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"go.uber.org/goleak"
	"google.golang.org/protobuf/proto"

	"github.com/madskrogh/herald/internal/delivery"
	"github.com/madskrogh/herald/internal/eventtype"
	handoffv1 "github.com/madskrogh/herald/internal/gen/herald/handoff/v1"
	"github.com/madskrogh/herald/internal/ingest"
	"github.com/madskrogh/herald/internal/natstest"
	"github.com/madskrogh/herald/internal/outbox"
	"github.com/madskrogh/herald/internal/pgtest"
	"github.com/madskrogh/herald/internal/telemetry/telemetrytest"
	"github.com/madskrogh/herald/internal/testmain"
)

func TestMain(m *testing.M) {
	// The leak check runs once the containers are gone, so their clients'
	// goroutines have stopped.
	goleak.VerifyTestMain(testRun(func() int {
		return testmain.RunCode(m, pgtest.Start, natstest.Start)
	}))
}

// testRun is a function that runs the tests and returns the exit code, as
// goleak.VerifyTestMain takes them.
type testRun func() int

func (f testRun) Run() int { return f() }

// accepted is when the tests' Messages are accepted, and handedOff when the
// relay hands them off. Postgres keeps microseconds, so they have none
// smaller.
var (
	accepted  = time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	handedOff = time.Date(2026, 11, 13, 9, 0, 5, 0, time.UTC)
)

// stored is when the dispatcher's intake stores the Deliveries, at which they
// are due.
var stored = time.Date(2026, 11, 13, 9, 0, 6, 0, time.UTC)

func TestRelayHandsOffAMessageWithItsDeliveries(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	env := newEnv(t)
	env.dispatcher(t, env.subject)
	app := env.application(t)
	endpoint1 := app.endpoint(t, "https://example.com/webhooks", nil)
	endpoint2 := app.endpoint(t, "https://example.org/hooks?app=7", []string{"invoice.*"})
	app.endpoint(t, "https://example.net/customers", []string{"customer.>"})
	msg := app.message(t, "invoice.paid", []byte(`{"invoice": 42}`))
	relay := env.relay(t, outbox.Config{})

	n, _, err := relay.RunOnce(t.Context(), handedOff)
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if n != 1 {
		t.Errorf("RunOnce handed off %d Messages, want 1", n)
	}

	want := []delivery.Delivery{
		{
			MessageID:     msg.ID,
			TenantID:      app.tenantID,
			ApplicationID: app.id,
			EventType:     "invoice.paid",
			Payload:       []byte(`{"invoice": 42}`),
			Endpoint: delivery.Endpoint{
				ID:             endpoint1,
				URL:            "https://example.com/webhooks",
				SigningSecrets: [][]byte{secretFor(endpoint1)},
			},
			State:         delivery.StatePending,
			NextAttemptAt: stored,
		},
		{
			MessageID:     msg.ID,
			TenantID:      app.tenantID,
			ApplicationID: app.id,
			EventType:     "invoice.paid",
			Payload:       []byte(`{"invoice": 42}`),
			Endpoint: delivery.Endpoint{
				ID:             endpoint2,
				URL:            "https://example.org/hooks?app=7",
				SigningSecrets: [][]byte{secretFor(endpoint2)},
			},
			State:         delivery.StatePending,
			NextAttemptAt: stored,
		},
	}
	// TestABatchContinuesEachMessagesTrace checks the trace context.
	ignoreTrace := cmpopts.IgnoreFields(delivery.Delivery{}, "TraceParent")
	if diff := cmp.Diff(want, env.storedDeliveries(t, msg), byEndpointURL, ignoreTrace); diff != "" {
		t.Errorf("stored Deliveries (-want +got):\n%s", diff)
	}

	// Handed off, the Message has left the outbox.
	n, _, err = relay.RunOnce(t.Context(), handedOff)
	if err != nil {
		t.Fatalf("second RunOnce: %v", err)
	}
	if n != 0 {
		t.Errorf("second RunOnce handed off %d Messages, want 0", n)
	}
}

func TestRelayKeepsMessagesWhenTheBatchIsNotCommitted(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	env := newEnv(t)
	app := env.application(t)
	app.endpoint(t, "https://example.com/webhooks", nil)
	msg := app.message(t, "invoice.paid", []byte(`{"invoice": 42}`))
	relay := env.relay(t, outbox.Config{})
	refuse := env.respond(t, env.subject, func(*handoffv1.Batch) *handoffv1.BatchReply {
		return &handoffv1.BatchReply{Committed: false, Error: "database unavailable"}
	})

	n, _, err := relay.RunOnce(t.Context(), handedOff)
	if err == nil {
		t.Error("RunOnce succeeded on a Batch that was not committed, want an error")
	}
	if n != 0 {
		t.Errorf("RunOnce handed off %d Messages, want 0", n)
	}

	// The Message waits in the outbox, and is sent again once a dispatcher
	// commits it.
	if err := refuse.Unsubscribe(); err != nil {
		t.Fatalf("unsubscribe: %v", err)
	}
	env.dispatcher(t, env.subject)
	n, _, err = relay.RunOnce(t.Context(), handedOff)
	if err != nil {
		t.Fatalf("second RunOnce: %v", err)
	}
	if n != 1 {
		t.Errorf("second RunOnce handed off %d Messages, want 1", n)
	}
	if got := len(env.storedDeliveries(t, msg)); got != 1 {
		t.Errorf("stored %d Deliveries, want 1", got)
	}
}

// TestRelayParksAMessageTheDispatcherAlwaysRejects sends a Batch with Messages
// that no dispatcher will ever store. The relay finds them, hands off the
// others, and leaves them out of later Batches.
func TestRelayParksAMessageTheDispatcherAlwaysRejects(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	tests := []struct {
		name string
		// messages is how many Messages are in the outbox.
		messages int
		// poison is which of the Messages, by position in the outbox, the
		// dispatcher rejects.
		poison []int
		// handedOff is how many of them the relay hands off.
		handedOff int
	}{
		{"first", 4, []int{0}, 3},
		{"in the middle", 4, []int{2}, 3},
		{"last", 4, []int{3}, 3},
		{"two of them", 4, []int{0, 2}, 2},
		// No Message of the Batch is committed, so only the rejections show
		// that the Messages are to blame.
		{"all of them", 4, []int{0, 1, 2, 3}, 0},
		{"alone in the outbox", 1, []int{0}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := newEnv(t)
			app := env.application(t)
			app.endpoint(t, "https://example.com/webhooks", nil)
			var messages []ingest.Message
			for i := range tt.messages {
				messages = append(messages, app.message(t, "invoice.paid", fmt.Appendf(nil, `{"invoice": %d}`, i)))
			}
			poison := map[string]bool{}
			var poisonIDs []uuid.UUID
			for _, i := range tt.poison {
				poison[messages[i].ID.String()] = true
				poisonIDs = append(poisonIDs, messages[i].ID)
			}
			relay := env.relay(t, outbox.Config{})
			rejected := env.rejecting(t, "payload violates a constraint", poisonIDs...)

			n, _, err := relay.RunOnce(t.Context(), handedOff)
			if err != nil {
				t.Fatalf("RunOnce: %v", err)
			}
			if n != tt.handedOff {
				t.Errorf("RunOnce handed off %d Messages, want %d", n, tt.handedOff)
			}
			// The control for the check below: the poison Messages did reach
			// the dispatcher, so the count can rise.
			if rejected.Load() == 0 {
				t.Error("the dispatcher rejected no Batch in the first round, want at least one")
			}
			for _, msg := range messages {
				want := !poison[msg.ID.String()]
				if got := env.isStored(t, msg); got != want {
					t.Errorf("Message %s: stored = %t, want %t", msg.ID, got, want)
				}
			}

			// The poison Messages are parked: later rounds leave them alone.
			rejectedBefore := rejected.Load()
			n, _, err = relay.RunOnce(t.Context(), handedOff)
			if err != nil {
				t.Fatalf("second RunOnce: %v", err)
			}
			if n != 0 {
				t.Errorf("second RunOnce handed off %d Messages, want 0", n)
			}
			if got := rejected.Load(); got != rejectedBefore {
				t.Errorf("the relay sent a parked Message %d more times, want 0", got-rejectedBefore)
			}
		})
	}
}

// TestRelayLogsAParkedMessageWithTheDispatchersError checks the record an
// operator, and later a metric, finds a parked Message by.
func TestRelayLogsAParkedMessageWithTheDispatchersError(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	env := newEnv(t)
	app := env.application(t)
	app.endpoint(t, "https://example.com/webhooks", nil)
	app.message(t, "invoice.paid", []byte(`{"invoice": 1}`))
	poison := app.message(t, "invoice.paid", []byte(`{"invoice": 2}`))
	env.rejecting(t, "payload violates a constraint", poison.ID)
	var logs bytes.Buffer
	relay := outbox.NewRelay(env.ingest, env.nc, outbox.Config{Subject: env.subject, TracerProvider: env.spans.Provider}, slog.New(slog.NewJSONHandler(&logs, nil)))

	if _, _, err := relay.RunOnce(t.Context(), handedOff); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}

	var got []map[string]any
	for line := range bytes.Lines(logs.Bytes()) {
		var record map[string]any
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatalf("decode log record %q: %v", line, err)
		}
		if record["msg"] == "message parked" {
			got = append(got, map[string]any{"message_id": record["message_id"], "error": record["error"]})
		}
	}
	want := []map[string]any{{"message_id": poison.ID.String(), "error": "payload violates a constraint"}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("\"message parked\" records (-want +got):\n%s", diff)
	}
}

// TestRelayParksAMessageTooLargeToSend has a Message in the outbox that alone
// exceeds the maximum NATS payload, which no Batch can hold. The relay parks
// it without sending, and hands off the Messages around it.
func TestRelayParksAMessageTooLargeToSend(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	env := newEnv(t)
	app := env.application(t)
	app.endpoint(t, "https://example.com/webhooks", nil)
	first := app.message(t, "invoice.paid", []byte(`{"invoice": 1}`))
	// Twice NATS's default maximum payload of 1 MiB.
	app.message(t, "invoice.paid", []byte(`"`+strings.Repeat("x", 2<<20-2)+`"`))
	last := app.message(t, "invoice.paid", []byte(`{"invoice": 3}`))
	relay := env.relay(t, outbox.Config{})
	dispatcherSubject := natstest.Subject(t)
	env.dispatcher(t, dispatcherSubject)
	var (
		mu   sync.Mutex
		seen []string // the IDs of the Messages the dispatchers were sent
	)
	env.respond(t, env.subject, func(batch *handoffv1.Batch) *handoffv1.BatchReply {
		mu.Lock()
		for _, m := range batch.GetMessages() {
			seen = append(seen, m.GetId())
		}
		mu.Unlock()
		return env.forward(t, dispatcherSubject, batch)
	})

	// Rounds go on until the outbox is empty. Each may park the Message or
	// hand off the others, but none fails.
	handedOffTotal := 0
	for round := 1; ; round++ {
		if round > 5 {
			t.Fatalf("the outbox is not empty after %d rounds", round-1)
		}
		n, more, err := relay.RunOnce(t.Context(), handedOff)
		if err != nil {
			t.Fatalf("round %d: RunOnce: %v", round, err)
		}
		handedOffTotal += n
		if !more && n == 0 {
			break
		}
	}

	if handedOffTotal != 2 {
		t.Errorf("the relay handed off %d Messages, want 2", handedOffTotal)
	}
	for _, msg := range []ingest.Message{first, last} {
		if got := len(env.storedDeliveries(t, msg)); got != 1 {
			t.Errorf("Message %s: stored %d Deliveries, want 1", msg.ID, got)
		}
	}
	// The dispatchers were sent the other two, and never the one that is too
	// large.
	mu.Lock()
	defer mu.Unlock()
	want := []string{first.ID.String(), last.ID.String()}
	if diff := cmp.Diff(want, seen, cmpopts.SortSlices(func(a, b string) bool { return a < b })); diff != "" {
		t.Errorf("Messages sent to the dispatchers (-want +got):\n%s", diff)
	}
}

// TestRelayParksNothingWhenTheDispatcherFailsAsAWhole refuses every Batch, as
// a dispatcher whose database is down does, whatever Messages it holds. No
// Message is to blame, so none is parked: they all wait in the outbox, and are
// handed off once the dispatcher recovers.
func TestRelayParksNothingWhenTheDispatcherFailsAsAWhole(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	env := newEnv(t)
	app := env.application(t)
	app.endpoint(t, "https://example.com/webhooks", nil)
	var backlog []ingest.Message
	for i := range 3 {
		backlog = append(backlog, app.message(t, "invoice.paid", fmt.Appendf(nil, `{"invoice": %d}`, i)))
	}
	relay := env.relay(t, outbox.Config{})
	down := env.respond(t, env.subject, func(*handoffv1.Batch) *handoffv1.BatchReply {
		return &handoffv1.BatchReply{Committed: false, Error: "database unavailable"}
	})

	n, _, err := relay.RunOnce(t.Context(), handedOff)
	if err == nil {
		t.Error("RunOnce succeeded while the dispatcher refused every Batch, want an error")
	}
	if n != 0 {
		t.Errorf("RunOnce handed off %d Messages, want 0", n)
	}

	if err := down.Unsubscribe(); err != nil {
		t.Fatalf("unsubscribe: %v", err)
	}
	env.dispatcher(t, env.subject)
	n, _, err = relay.RunOnce(t.Context(), handedOff)
	if err != nil {
		t.Fatalf("second RunOnce: %v", err)
	}
	if n != len(backlog) {
		t.Errorf("second RunOnce handed off %d Messages, want %d", n, len(backlog))
	}
	for _, msg := range backlog {
		if got := len(env.storedDeliveries(t, msg)); got != 1 {
			t.Errorf("Message %s: stored %d Deliveries, want 1", msg.ID, got)
		}
	}
}

// TestRelayParksNothingWhenTheDispatcherFailsDuringTheSearch has a dispatcher
// that rejects a Batch, commits the first Message alone, and then fails as a
// whole before the second is sent alone. The second was never rejected alone,
// so it isn't parked: the round fails, and both Messages wait in the outbox
// until a dispatcher stores them.
func TestRelayParksNothingWhenTheDispatcherFailsDuringTheSearch(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	env := newEnv(t)
	app := env.application(t)
	app.endpoint(t, "https://example.com/webhooks", nil)
	first := app.message(t, "invoice.paid", []byte(`{"invoice": 1}`))
	second := app.message(t, "invoice.paid", []byte(`{"invoice": 2}`))
	relay := env.relay(t, outbox.Config{})
	dispatcherSubject := natstest.Subject(t)
	env.dispatcher(t, dispatcherSubject)
	var batches atomic.Int32
	failing := env.respond(t, env.subject, func(batch *handoffv1.Batch) *handoffv1.BatchReply {
		switch batches.Add(1) {
		case 1:
			return rejection("payload violates a constraint")
		case 2:
			return env.forward(t, dispatcherSubject, batch)
		default:
			return &handoffv1.BatchReply{Committed: false, Error: "database unavailable"}
		}
	})

	n, _, err := relay.RunOnce(t.Context(), handedOff)
	if err == nil {
		t.Error("RunOnce succeeded while the dispatcher failed as a whole, want an error")
	}
	if n != 0 {
		t.Errorf("RunOnce handed off %d Messages, want 0", n)
	}
	// The control for the check below: the round got as far as sending the
	// second Message alone, where the old rule would have parked it.
	if got := batches.Load(); got != 3 {
		t.Errorf("the dispatcher was sent %d Batches, want 3", got)
	}
	want := []ingest.MessageStatus{{ID: first.ID}, {ID: second.ID}}
	if diff := cmp.Diff(want, env.tenantMessages(t, app)); diff != "" {
		t.Errorf("Messages after the failed round (-want +got):\n%s", diff)
	}

	if err := failing.Unsubscribe(); err != nil {
		t.Fatalf("unsubscribe: %v", err)
	}
	env.dispatcher(t, env.subject)
	n, _, err = relay.RunOnce(t.Context(), handedOff)
	if err != nil {
		t.Fatalf("second RunOnce: %v", err)
	}
	if n != 2 {
		t.Errorf("second RunOnce handed off %d Messages, want 2", n)
	}
}

// TestRelayParksNothingTheDispatcherDoesNotSayItRejects has a dispatcher that
// predates rejected: it refuses one Message, alone or with the other, and
// stores the other alone, without saying it rejects anything. Only a
// rejection blames a Message, so none is parked, and the round fails.
func TestRelayParksNothingTheDispatcherDoesNotSayItRejects(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	env := newEnv(t)
	app := env.application(t)
	app.endpoint(t, "https://example.com/webhooks", nil)
	good := app.message(t, "invoice.paid", []byte(`{"invoice": 1}`))
	bad := app.message(t, "invoice.paid", []byte(`{"invoice": 2}`))
	relay := env.relay(t, outbox.Config{})
	dispatcherSubject := natstest.Subject(t)
	env.dispatcher(t, dispatcherSubject)
	env.respond(t, env.subject, func(batch *handoffv1.Batch) *handoffv1.BatchReply {
		for _, m := range batch.GetMessages() {
			if m.GetId() == bad.ID.String() {
				return &handoffv1.BatchReply{Committed: false, Error: "payload violates a constraint"}
			}
		}
		return env.forward(t, dispatcherSubject, batch)
	})

	n, _, err := relay.RunOnce(t.Context(), handedOff)
	if err == nil {
		t.Error("RunOnce succeeded on a Batch that was not committed, want an error")
	}
	if n != 0 {
		t.Errorf("RunOnce handed off %d Messages, want 0", n)
	}
	want := []ingest.MessageStatus{{ID: good.ID}, {ID: bad.ID}}
	if diff := cmp.Diff(want, env.tenantMessages(t, app)); diff != "" {
		t.Errorf("Messages after the round (-want +got):\n%s", diff)
	}
}

// TestRelayHandsOffAMessageAnOperatorUnparks parks a Message the dispatcher
// rejects, then has an operator clear its parking time and error once the
// dispatcher takes it. The Message is back in the outbox, and the next round
// hands it off.
func TestRelayHandsOffAMessageAnOperatorUnparks(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	env := newEnv(t)
	app := env.application(t)
	app.endpoint(t, "https://example.com/webhooks", nil)
	msg := app.message(t, "invoice.paid", []byte(`{"invoice": 1}`))
	relay := env.relay(t, outbox.Config{})
	dispatcherSubject := natstest.Subject(t)
	env.dispatcher(t, dispatcherSubject)
	var fixed atomic.Bool
	env.respond(t, env.subject, func(batch *handoffv1.Batch) *handoffv1.BatchReply {
		if !fixed.Load() {
			return rejection("payload violates a constraint")
		}
		return env.forward(t, dispatcherSubject, batch)
	})
	if _, _, err := relay.RunOnce(t.Context(), handedOff); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if diff := cmp.Diff([]ingest.MessageStatus{{ID: msg.ID, Parked: true}}, env.tenantMessages(t, app)); diff != "" {
		t.Fatalf("Messages after the first round (-want +got):\n%s", diff)
	}

	fixed.Store(true)
	if err := env.ingest.UnparkMessage(t.Context(), msg.ID); err != nil {
		t.Fatalf("UnparkMessage: %v", err)
	}
	n, _, err := relay.RunOnce(t.Context(), handedOff)
	if err != nil {
		t.Fatalf("second RunOnce: %v", err)
	}
	if n != 1 {
		t.Errorf("second RunOnce handed off %d Messages, want 1", n)
	}
	if diff := cmp.Diff([]ingest.MessageStatus{{ID: msg.ID, HandedOff: true}}, env.tenantMessages(t, app)); diff != "" {
		t.Errorf("Messages after the second round (-want +got):\n%s", diff)
	}
	if !env.isStored(t, msg) {
		t.Error("the dispatcher didn't store the unparked Message")
	}
}

// TestRelayReportsANATSConnectionNotYetMade runs a round on a connection that
// has never reached NATS, as herald-api's is when it starts while NATS is
// away.
func TestRelayReportsANATSConnectionNotYetMade(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	env := newEnv(t)
	app := env.application(t)
	app.endpoint(t, "https://example.com/webhooks", nil)
	app.message(t, "invoice.paid", []byte(`{"invoice": 42}`))
	// Nothing listens on port 1.
	nc, err := nats.Connect("nats://127.0.0.1:1", nats.RetryOnFailedConnect(true), nats.MaxReconnects(-1))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(nc.Close)
	relay := outbox.NewRelay(env.ingest, nc, outbox.Config{Subject: env.subject, TracerProvider: env.spans.Provider}, slog.New(slog.DiscardHandler))

	n, _, err := relay.RunOnce(t.Context(), handedOff)
	if err == nil || !strings.Contains(err.Error(), "not connected to NATS") {
		t.Errorf("RunOnce error = %v, want one saying it is not connected to NATS", err)
	}
	if n != 0 {
		t.Errorf("RunOnce handed off %d Messages, want 0", n)
	}
}

// TestRelayResendsABatchWhoseReplyIsLost loses the reply to a Batch the
// dispatcher committed. The relay sends it again, and the dispatcher keeps
// one copy of each Delivery.
func TestRelayResendsABatchWhoseReplyIsLost(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	env := newEnv(t)
	app := env.application(t)
	app.endpoint(t, "https://example.com/webhooks", nil)
	app.endpoint(t, "https://example.org/hooks", nil)
	msg := app.message(t, "invoice.paid", []byte(`{"invoice": 42}`))
	relay := env.relay(t, outbox.Config{RequestTimeout: time.Second})
	// The dispatcher listens on a subject of its own, and the relay's subject
	// forwards to it, losing the first reply.
	dispatcherSubject := natstest.Subject(t)
	env.dispatcher(t, dispatcherSubject)
	var batches atomic.Int32
	env.respond(t, env.subject, func(batch *handoffv1.Batch) *handoffv1.BatchReply {
		reply := env.forward(t, dispatcherSubject, batch)
		if batches.Add(1) == 1 {
			return nil
		}
		return reply
	})

	n, _, err := relay.RunOnce(t.Context(), handedOff)
	if err == nil {
		t.Error("RunOnce succeeded without a reply, want an error")
	}
	if n != 0 {
		t.Errorf("RunOnce handed off %d Messages, want 0", n)
	}
	n, _, err = relay.RunOnce(t.Context(), handedOff)
	if err != nil {
		t.Fatalf("second RunOnce: %v", err)
	}
	if n != 1 {
		t.Errorf("second RunOnce handed off %d Messages, want 1", n)
	}

	if got := batches.Load(); got != 2 {
		t.Errorf("the relay sent %d Batches, want 2", got)
	}
	if got := len(env.storedDeliveries(t, msg)); got != 2 {
		t.Errorf("stored %d Deliveries, want 2", got)
	}
	if got, want := env.storedDeliveryCount(t), 2; got != want {
		t.Errorf("the delivery schema holds %d Deliveries, want %d", got, want)
	}
}

func TestRelayDrainsTheBacklogOnceADispatcherStarts(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	env := newEnv(t)
	app := env.application(t)
	app.endpoint(t, "https://example.com/webhooks", nil)
	var backlog []ingest.Message
	for i := range 3 {
		backlog = append(backlog, app.message(t, "invoice.paid", fmt.Appendf(nil, `{"invoice": %d}`, i)))
	}
	relay := env.relay(t, outbox.Config{})

	// No dispatcher is running.
	n, _, err := relay.RunOnce(t.Context(), handedOff)
	if err == nil {
		t.Error("RunOnce succeeded with no dispatcher running, want an error")
	}
	if n != 0 {
		t.Errorf("RunOnce handed off %d Messages, want 0", n)
	}

	env.dispatcher(t, env.subject)
	n, _, err = relay.RunOnce(t.Context(), handedOff)
	if err != nil {
		t.Fatalf("RunOnce with a dispatcher: %v", err)
	}
	if n != 3 {
		t.Errorf("RunOnce with a dispatcher handed off %d Messages, want 3", n)
	}
	for _, msg := range backlog {
		if got := len(env.storedDeliveries(t, msg)); got != 1 {
			t.Errorf("Message %s: stored %d Deliveries, want 1", msg.ID, got)
		}
	}
}

// TestConcurrentRelaysSendDifferentMessages holds one relay's Batch in flight
// while a second relay runs a round. The second relay must send another
// Message, not the one in flight.
func TestConcurrentRelaysSendDifferentMessages(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	env := newEnv(t)
	app := env.application(t)
	app.endpoint(t, "https://example.com/webhooks", nil)
	msg1 := app.message(t, "invoice.paid", []byte(`{"invoice": 1}`))
	msg2 := app.message(t, "invoice.paid", []byte(`{"invoice": 2}`))
	cfg := outbox.Config{MaxMessages: 1}
	relay1, relay2 := env.relay(t, cfg), env.relay(t, cfg)

	// In front of the dispatcher, a responder records which Messages are in
	// flight, and holds the first Batch until it is released.
	dispatcherSubject := natstest.Subject(t)
	env.dispatcher(t, dispatcherSubject)
	var (
		mu       sync.Mutex
		inFlight = map[string]bool{}
		sent     [][]string // the Message IDs of each Batch
		overlaps []string   // Message IDs sent while already in flight
	)
	held, release := make(chan struct{}), make(chan struct{})
	nc := natstest.Connect(t)
	sub, err := nc.Subscribe(env.subject, func(m *nats.Msg) {
		// Each Batch is answered on a goroutine of its own, so holding one
		// doesn't hold up the next.
		go func() {
			var batch handoffv1.Batch
			if err := proto.Unmarshal(m.Data, &batch); err != nil {
				t.Errorf("decode batch: %v", err)
				return
			}
			var ids []string
			for _, msg := range batch.GetMessages() {
				ids = append(ids, msg.GetId())
			}
			mu.Lock()
			for _, id := range ids {
				if inFlight[id] {
					overlaps = append(overlaps, id)
				}
				inFlight[id] = true
			}
			sent = append(sent, ids)
			first := len(sent) == 1
			mu.Unlock()
			if first {
				close(held)
				<-release
			}
			reply := env.forward(t, dispatcherSubject, &batch)
			mu.Lock()
			for _, id := range ids {
				delete(inFlight, id)
			}
			mu.Unlock()
			data, err := proto.Marshal(reply)
			if err != nil {
				t.Errorf("encode reply: %v", err)
				return
			}
			_ = m.Respond(data)
		}()
	})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if err := nc.Flush(); err != nil {
		t.Fatalf("flush subscription: %v", err)
	}
	t.Cleanup(func() { _ = sub.Unsubscribe() })

	first := runOnceInBackground(t, relay1)
	awaitHeld(t, held, first)
	n, _, err := relay2.RunOnce(t.Context(), handedOff)
	close(release)
	if err != nil {
		t.Errorf("second relay's RunOnce: %v", err)
	}
	if n != 1 {
		t.Errorf("second relay handed off %d Messages, want 1", n)
	}
	r := <-first
	if r.err != nil {
		t.Errorf("first relay's RunOnce: %v", r.err)
	}
	if r.n != 1 {
		t.Errorf("first relay handed off %d Messages, want 1", r.n)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(overlaps) > 0 {
		t.Errorf("Messages sent while already in flight: %v", overlaps)
	}
	// The oldest Message goes first.
	want := [][]string{{msg1.ID.String()}, {msg2.ID.String()}}
	if diff := cmp.Diff(want, sent); diff != "" {
		t.Errorf("Batches sent (-want +got):\n%s", diff)
	}
}

// TestRelayKeepsBatchesUnderTheMaximumMessageSize hands off the largest
// Messages Herald accepts: a 256 KiB payload to 100 Endpoints, each with a
// 2048-byte URL. One takes about 480 KB in a Batch, so three don't fit under
// NATS's 1 MB maximum, and they go in more than one round.
func TestRelayKeepsBatchesUnderTheMaximumMessageSize(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	env := newEnv(t)
	env.dispatcher(t, env.subject)
	app := env.application(t)
	for i := range ingest.MaxEndpoints {
		prefix := fmt.Sprintf("https://example.com/%03d/", i)
		app.endpoint(t, prefix+strings.Repeat("a", 2048-len(prefix)), nil)
	}
	payload := []byte(`"` + strings.Repeat("x", 256<<10-2) + `"`)
	var messages []ingest.Message
	for range 3 {
		messages = append(messages, app.message(t, "invoice.paid", payload))
	}
	relay := env.relay(t, outbox.Config{})

	var rounds []int
	for total := 0; total < len(messages); {
		n, _, err := relay.RunOnce(t.Context(), handedOff)
		if err != nil {
			t.Fatalf("round %d: RunOnce: %v", len(rounds)+1, err)
		}
		if n == 0 {
			t.Fatalf("round %d handed off nothing, with %d Messages left", len(rounds)+1, len(messages)-total)
		}
		rounds = append(rounds, n)
		total += n
	}

	// Two fit in a Batch, and the third waits for the next round.
	if diff := cmp.Diff([]int{2, 1}, rounds); diff != "" {
		t.Errorf("Messages handed off per round (-want +got):\n%s", diff)
	}
	for _, msg := range messages {
		if got := len(env.storedDeliveries(t, msg)); got != ingest.MaxEndpoints {
			t.Errorf("Message %s: stored %d Deliveries, want %d", msg.ID, got, ingest.MaxEndpoints)
		}
	}
}

// TestRelayClaimsNoMoreThanFitsAfterAFullBatch has a relay hand off large
// Messages, two to a Batch. Once a round has shown how many fit, the next
// claims only one more than that, leaving the rest unlocked for another relay.
func TestRelayClaimsNoMoreThanFitsAfterAFullBatch(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	env := newEnv(t)
	app := env.application(t)
	app.endpoint(t, "https://example.com/webhooks", nil)
	var messages []ingest.Message
	for range 6 {
		messages = append(messages, app.message(t, "invoice.paid", largePayload))
	}
	relay1, relay2 := env.relay(t, outbox.Config{}), env.relay(t, outbox.Config{})
	held, release := env.holdBatch(t, 2)

	// The first round claims every Message and learns that two fit.
	n, _, err := relay1.RunOnce(t.Context(), handedOff)
	if err != nil {
		t.Fatalf("first round: %v", err)
	}
	if n != 2 {
		t.Fatalf("first round handed off %d Messages, want 2", n)
	}
	// The second claims three (Messages 3 to 5), and is held in flight.
	second := runOnceInBackground(t, relay1)
	awaitHeld(t, held, second)
	// Message 6 is not locked by the round in flight, so another relay hands
	// it off meanwhile.
	n, _, err = relay2.RunOnce(t.Context(), handedOff)
	release()
	if err != nil {
		t.Errorf("other relay's round: %v", err)
	}
	if n != 1 {
		t.Errorf("other relay handed off %d Messages, want 1", n)
	}
	if got := len(env.storedDeliveries(t, messages[5])); got != 1 {
		t.Errorf("Message 6: stored %d Deliveries, want 1", got)
	}
	if r := <-second; r.err != nil || r.n != 2 {
		t.Errorf("second round handed off %d Messages (error %v), want 2", r.n, r.err)
	}
}

func TestRelayReportsWhetherMoreMessagesMayBeWaiting(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	tests := []struct {
		name        string
		payloads    [][]byte
		maxMessages int
		wantN       int
		wantMore    bool
	}{
		{
			name:        "outbox empty",
			maxMessages: 2,
			wantN:       0,
			wantMore:    false,
		},
		{
			name:        "claimed fewer than it asked for and sent them all",
			payloads:    [][]byte{[]byte(`{"invoice": 1}`)},
			maxMessages: 2,
			wantN:       1,
			wantMore:    false,
		},
		{
			name:        "claimed as many as it asked for",
			payloads:    [][]byte{[]byte(`{"invoice": 1}`), []byte(`{"invoice": 2}`)},
			maxMessages: 2,
			wantN:       2,
			wantMore:    true,
		},
		{
			name:        "sent fewer than it claimed",
			payloads:    [][]byte{largePayload, largePayload, largePayload},
			maxMessages: 4,
			wantN:       2,
			wantMore:    true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := newEnv(t)
			env.dispatcher(t, env.subject)
			app := env.application(t)
			app.endpoint(t, "https://example.com/webhooks", nil)
			for _, p := range tt.payloads {
				app.message(t, "invoice.paid", p)
			}
			relay := env.relay(t, outbox.Config{MaxMessages: tt.maxMessages})

			n, more, err := relay.RunOnce(t.Context(), handedOff)
			if err != nil {
				t.Fatalf("RunOnce: %v", err)
			}
			if n != tt.wantN || more != tt.wantMore {
				t.Errorf("RunOnce = (%d, more %t), want (%d, more %t)", n, more, tt.wantN, tt.wantMore)
			}
		})
	}
}

// TestRelayReportsNothingMoreWaitingWhenOtherRoundsHoldTheRest holds one
// relay's round in flight, with two Messages locked, while a second relay asks
// for two. It can claim only the third, and reports nothing more waiting,
// though the outbox isn't empty: the locked Messages are being handed off, and
// claiming again at once would find them still locked. (TestPollPacesRounds
// shows that the next round then waits a poll interval.)
func TestRelayReportsNothingMoreWaitingWhenOtherRoundsHoldTheRest(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	env := newEnv(t)
	app := env.application(t)
	app.endpoint(t, "https://example.com/webhooks", nil)
	var messages []ingest.Message
	for i := range 3 {
		messages = append(messages, app.message(t, "invoice.paid", fmt.Appendf(nil, `{"invoice": %d}`, i)))
	}
	cfg := outbox.Config{MaxMessages: 2}
	relay1, relay2 := env.relay(t, cfg), env.relay(t, cfg)
	held, release := env.holdBatch(t, 1)

	first := runOnceInBackground(t, relay1)
	awaitHeld(t, held, first)
	n, more, err := relay2.RunOnce(t.Context(), handedOff)
	release()
	if err != nil {
		t.Fatalf("second relay's RunOnce: %v", err)
	}
	if n != 1 || more {
		t.Errorf("second relay's RunOnce = (%d, more %t), want (1, more false)", n, more)
	}
	if got := len(env.storedDeliveries(t, messages[2])); got != 1 {
		t.Errorf("Message 3: stored %d Deliveries, want 1", got)
	}
	if r := <-first; r.err != nil || r.n != 2 {
		t.Errorf("first relay handed off %d Messages (error %v), want 2", r.n, r.err)
	}
}

// TestRelayClaimsMoreAgainOnceMessagesFit has a relay hand off three large
// Messages, two to a Batch, and then small ones. Once its rounds send all they
// claim again, each claims twice as many as the last, up to MaxMessages.
func TestRelayClaimsMoreAgainOnceMessagesFit(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	env := newEnv(t)
	env.dispatcher(t, env.subject)
	app := env.application(t)
	app.endpoint(t, "https://example.com/webhooks", nil)
	for range 3 {
		app.message(t, "invoice.paid", largePayload)
	}
	for i := range 25 {
		app.message(t, "invoice.paid", fmt.Appendf(nil, `{"invoice": %d}`, i))
	}
	relay := env.relay(t, outbox.Config{MaxMessages: 8})

	var rounds []int
	for {
		n, _, err := relay.RunOnce(t.Context(), handedOff)
		if err != nil {
			t.Fatalf("round %d: RunOnce: %v", len(rounds)+1, err)
		}
		if n == 0 {
			break
		}
		rounds = append(rounds, n)
	}

	// The first round claims 8 and sends the 2 large Messages that fit. The
	// second claims 3 (the third large one and 2 small), and sends them all.
	// The next claim 6, then 8, the most they may, and the last takes the one
	// left.
	if diff := cmp.Diff([]int{2, 3, 6, 8, 8, 1}, rounds); diff != "" {
		t.Errorf("Messages handed off per round (-want +got):\n%s", diff)
	}
}

// largePayload is about 400 KB, so two Messages with it fit in a Batch under
// NATS's 1 MB maximum, and three don't.
var largePayload = []byte(`"` + strings.Repeat("x", 400_000) + `"`)

// byEndpointURL compares Deliveries in any order: a Message's Deliveries are
// in Endpoint ID order, and the tests' Endpoint IDs are random.
var byEndpointURL = cmpopts.SortSlices(func(a, b delivery.Delivery) bool {
	return a.Endpoint.URL < b.Endpoint.URL
})

// env is one test's ingest and delivery schemas, in a database of its own,
// and a NATS subject of its own.
type env struct {
	ingest   *ingest.Store
	delivery *delivery.Store
	pool     *pgxpool.Pool
	nc       *nats.Conn
	subject  string
	// spans records the relay's and the dispatchers' spans, and checks them
	// against the schema.
	spans *telemetrytest.Recorder
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dbURL := pgtest.NewDatabase(t)
	discard := slog.New(slog.DiscardHandler)
	if err := ingest.Migrate(t.Context(), dbURL, discard); err != nil {
		t.Fatalf("migrate ingest: %v", err)
	}
	if err := delivery.Migrate(t.Context(), dbURL, discard); err != nil {
		t.Fatalf("migrate delivery: %v", err)
	}
	pool, err := pgxpool.New(t.Context(), dbURL)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	return &env{
		ingest:   ingest.NewStore(pool),
		delivery: delivery.NewStore(pool),
		pool:     pool,
		nc:       natstest.Connect(t),
		subject:  natstest.Subject(t),
		spans:    telemetrytest.NewRecorder(t),
	}
}

// dispatcher subscribes a dispatcher's intake to subject, as one of the
// dispatchers' queue group, until t finishes.
func (e *env) dispatcher(t *testing.T, subject string) {
	t.Helper()
	nc := natstest.Connect(t)
	in := delivery.NewIntake(e.delivery, func() time.Time { return stored }, e.spans.Provider, slog.New(slog.DiscardHandler))
	sub, err := in.Subscribe(context.WithoutCancel(t.Context()), nc, subject, "dispatchers")
	if err != nil {
		t.Fatalf("subscribe intake: %v", err)
	}
	t.Cleanup(func() { _ = sub.Unsubscribe() })
}

// respond answers the Batches sent to subject with the reply answer returns,
// until t finishes or the subscription it returns is unsubscribed. It stands
// in for a dispatcher that misbehaves.
func (e *env) respond(t *testing.T, subject string, answer func(*handoffv1.Batch) *handoffv1.BatchReply) *nats.Subscription {
	t.Helper()
	nc := natstest.Connect(t)
	sub, err := nc.Subscribe(subject, func(m *nats.Msg) {
		var batch handoffv1.Batch
		if err := proto.Unmarshal(m.Data, &batch); err != nil {
			t.Errorf("respond: decode batch: %v", err)
			return
		}
		reply := answer(&batch)
		if reply == nil {
			return // No reply, as if it was lost.
		}
		data, err := proto.Marshal(reply)
		if err != nil {
			t.Errorf("respond: encode reply: %v", err)
			return
		}
		if err := m.Respond(data); err != nil {
			t.Errorf("respond: %v", err)
		}
	})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if err := nc.Flush(); err != nil {
		t.Fatalf("flush subscription: %v", err)
	}
	t.Cleanup(func() { _ = sub.Unsubscribe() })
	return sub
}

// holdBatch puts a responder in front of a dispatcher, on the test's subject,
// that holds the nth Batch sent to it (counting from 1): held is closed once
// that Batch arrives, and it goes on to the dispatcher once release is
// called. Other Batches go on at once. The held Batch is released when t
// finishes, if not before, and t waits for every Batch to be answered.
func (e *env) holdBatch(t *testing.T, nth int) (held <-chan struct{}, release func()) {
	t.Helper()
	dispatcherSubject := natstest.Subject(t)
	e.dispatcher(t, dispatcherSubject)
	var (
		batches  atomic.Int64
		inFlight sync.WaitGroup
	)
	heldCh, releaseCh := make(chan struct{}), make(chan struct{})
	release = sync.OnceFunc(func() { close(releaseCh) })
	nc := natstest.Connect(t)
	sub, err := nc.Subscribe(e.subject, func(m *nats.Msg) {
		// Answered on a goroutine of its own, so holding one Batch doesn't
		// hold up the next.
		inFlight.Go(func() {
			var batch handoffv1.Batch
			if err := proto.Unmarshal(m.Data, &batch); err != nil {
				t.Errorf("decode batch: %v", err)
				return
			}
			if batches.Add(1) == int64(nth) {
				close(heldCh)
				<-releaseCh
			}
			data, err := proto.Marshal(e.forward(t, dispatcherSubject, &batch))
			if err != nil {
				t.Errorf("encode reply: %v", err)
				return
			}
			_ = m.Respond(data)
		})
	})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if err := nc.Flush(); err != nil {
		t.Fatalf("flush subscription: %v", err)
	}
	// Runs before the dispatcher's and the connections' cleanups, which were
	// registered earlier, so the Batches in flight can still be answered.
	t.Cleanup(func() {
		_ = sub.Unsubscribe()
		release()
		inFlight.Wait()
	})
	return heldCh, release
}

// awaitHeld waits until held is closed, and fails t if the round whose Batch
// it waits for ends first: without a Batch, nothing would close held.
func awaitHeld(t *testing.T, held <-chan struct{}, round <-chan roundResult) {
	t.Helper()
	select {
	case <-held:
	case r := <-round:
		t.Fatalf("round ended before its Batch was held: handed off %d Messages (error %v)", r.n, r.err)
	}
}

// roundResult is what a relay's RunOnce returned, apart from more.
type roundResult struct {
	n   int
	err error
}

// runOnceInBackground runs a round of relay on a goroutine of its own, and
// returns where its result arrives.
func runOnceInBackground(t *testing.T, relay *outbox.Relay) <-chan roundResult {
	t.Helper()
	result := make(chan roundResult, 1)
	go func() {
		n, _, err := relay.RunOnce(t.Context(), handedOff)
		result <- roundResult{n, err}
	}()
	return result
}

// rejecting puts a dispatcher behind the test's subject that rejects, with
// reason, every Batch that holds one of the bad Messages, as a database
// constraint would, and stores the rest. It returns how many Batches it has
// rejected.
func (e *env) rejecting(t *testing.T, reason string, bad ...uuid.UUID) *atomic.Int32 {
	t.Helper()
	dispatcherSubject := natstest.Subject(t)
	e.dispatcher(t, dispatcherSubject)
	var rejected atomic.Int32
	e.respond(t, e.subject, func(batch *handoffv1.Batch) *handoffv1.BatchReply {
		for _, m := range batch.GetMessages() {
			if slices.ContainsFunc(bad, func(id uuid.UUID) bool { return id.String() == m.GetId() }) {
				rejected.Add(1)
				return rejection(reason)
			}
		}
		return e.forward(t, dispatcherSubject, batch)
	})
	return &rejected
}

// rejection is a dispatcher's reply to a Batch it rejects, with reason, for
// what it holds.
func rejection(reason string) *handoffv1.BatchReply {
	return &handoffv1.BatchReply{Committed: false, Error: reason, Rejected: true}
}

// forward sends batch to subject, as the relay would, and returns the reply.
func (e *env) forward(t *testing.T, subject string, batch *handoffv1.Batch) *handoffv1.BatchReply {
	t.Helper()
	data, err := proto.Marshal(batch)
	if err != nil {
		t.Errorf("forward: encode batch: %v", err)
		return nil
	}
	resp, err := e.nc.Request(subject, data, 10*time.Second)
	if err != nil {
		t.Errorf("forward: %v", err)
		return nil
	}
	var reply handoffv1.BatchReply
	if err := proto.Unmarshal(resp.Data, &reply); err != nil {
		t.Errorf("forward: decode reply: %v", err)
		return nil
	}
	return &reply
}

// storedDeliveryCount counts the Deliveries in the delivery schema. Whether a
// resend adds rows is a property of storage that delivery.Store deliberately
// doesn't show, so this is a fixed, read-only SELECT rather than a query.
func (e *env) storedDeliveryCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(t.Context(), "SELECT count(*) FROM delivery.deliveries").Scan(&n); err != nil {
		t.Fatalf("count deliveries: %v", err)
	}
	return n
}

// relay returns a relay that sends Batches to the test's subject. Fields of
// cfg left zero get the relay's defaults.
func (e *env) relay(t *testing.T, cfg outbox.Config) *outbox.Relay {
	t.Helper()
	cfg.Subject = e.subject
	cfg.TracerProvider = e.spans.Provider
	return outbox.NewRelay(e.ingest, e.nc, cfg, slog.New(slog.DiscardHandler))
}

// isStored reports whether the dispatcher stored msg's Delivery. msg has one.
func (e *env) isStored(t *testing.T, msg ingest.Message) bool {
	t.Helper()
	_, err := e.delivery.Delivery(t.Context(), msg.Deliveries[0].ID)
	if err != nil && !errors.Is(err, delivery.ErrNotFound) {
		t.Fatalf("Delivery(%s): %v", msg.Deliveries[0].ID, err)
	}
	return err == nil
}

// tenantMessages returns where each of a's Tenant's Messages is, in ID
// order.
func (e *env) tenantMessages(t *testing.T, a app) []ingest.MessageStatus {
	t.Helper()
	got, err := e.ingest.TenantMessages(t.Context(), a.tenantID)
	if err != nil {
		t.Fatalf("TenantMessages: %v", err)
	}
	return got
}

// storedDeliveries returns msg's Deliveries as the dispatcher stored them,
// in msg's order, with their IDs cleared so they compare with literals.
func (e *env) storedDeliveries(t *testing.T, msg ingest.Message) []delivery.Delivery {
	t.Helper()
	var got []delivery.Delivery
	for _, d := range msg.Deliveries {
		stored, err := e.delivery.Delivery(t.Context(), d.ID)
		if err != nil {
			t.Errorf("Delivery(%s): %v", d.ID, err)
			continue
		}
		stored.ID = uuid.UUID{}
		got = append(got, stored)
	}
	return got
}

// app is an Application of a Tenant's of its own.
type app struct {
	store    *ingest.Store
	tenantID uuid.UUID
	id       uuid.UUID
}

func (e *env) application(t *testing.T) app {
	t.Helper()
	tenant, err := e.ingest.CreateTenant(t.Context(), "Acme")
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	a, err := e.ingest.CreateApplication(t.Context(), tenant.ID, "Billing")
	if err != nil {
		t.Fatalf("CreateApplication: %v", err)
	}
	return app{store: e.ingest, tenantID: tenant.ID, id: a.ID}
}

// endpoint creates an Endpoint of the Application, with the signing secret
// secretFor(its ID), and returns its ID.
func (a app) endpoint(t *testing.T, url string, filter []string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := a.store.CreateEndpoint(t.Context(), ingest.NewEndpoint{
		ID:                      id,
		TenantID:                a.tenantID,
		ApplicationID:           a.id,
		URL:                     url,
		Filter:                  filter,
		SigningSecretCiphertext: secretFor(id),
	})
	if err != nil {
		t.Fatalf("CreateEndpoint: %v", err)
	}
	return id
}

// message accepts a Message for the Application.
func (a app) message(t *testing.T, eventType string, payload []byte) ingest.Message {
	t.Helper()
	return a.newMessage(t, eventType, payload, "")
}

// messageInTrace accepts a Message for the Application under the trace
// context traceparent, or none if it is empty.
func (a app) messageInTrace(t *testing.T, traceparent string) ingest.Message {
	t.Helper()
	return a.newMessage(t, "invoice.paid", []byte(`{"invoice": 1}`), traceparent)
}

func (a app) newMessage(t *testing.T, eventType string, payload []byte, traceparent string) ingest.Message {
	t.Helper()
	et, err := eventtype.ParseEventType(eventType)
	if err != nil {
		t.Fatalf("parse event type: %v", err)
	}
	msg, _, err := a.store.CreateMessage(t.Context(), ingest.NewMessage{
		TenantID:      a.tenantID,
		ApplicationID: a.id,
		EventType:     et,
		Payload:       payload,
		TraceParent:   traceparent,
	}, accepted)
	if err != nil {
		t.Fatalf("CreateMessage: %v", err)
	}
	return msg
}

// secretFor returns the stand-in for an Endpoint's encrypted signing secret.
// The relay carries it as opaque bytes, so it needn't be real ciphertext.
func secretFor(endpointID uuid.UUID) []byte {
	return []byte("ciphertext-" + endpointID.String())
}

// TestRelayLeavesAMessageOlderThanRetention checks R-18: a Message still in
// the Outbox once it is older than `retention` isn't handed off, but left for
// a retention round to delete. A positive control a second earlier hands it
// off.
func TestRelayLeavesAMessageOlderThanRetention(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	// The spec's `retention`, written out.
	const retention = 30 * 24 * time.Hour
	for _, tt := range []struct {
		name string
		age  time.Duration
		want int
	}{
		{"a second before retention", retention - time.Second, 1},
		{"a second after retention", retention + time.Second, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := newEnv(t)
			env.dispatcher(t, env.subject)
			app := env.application(t)
			app.endpoint(t, "https://example.com/webhooks", nil)
			msg := app.message(t, "invoice.paid", []byte(`{"invoice": 42}`))
			relay := env.relay(t, outbox.Config{})

			n, _, err := relay.RunOnce(t.Context(), accepted.Add(tt.age))
			if err != nil {
				t.Fatalf("RunOnce: %v", err)
			}
			if n != tt.want {
				t.Errorf("RunOnce handed off %d Messages, want %d", n, tt.want)
			}
			if got := env.isStored(t, msg); got != (tt.want == 1) {
				t.Errorf("stored by the dispatcher = %v, want %v", got, tt.want == 1)
			}
		})
	}
}
