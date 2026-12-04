package retention_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"
	"time"
	"uuid"

	"github.com/google/go-cmp/cmp"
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
	"github.com/madskrogh/herald/internal/retention"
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

// The spec's `retention` and `retention-lag`, written out rather than taken
// from the code they check.
const (
	retentionPeriod = 30 * 24 * time.Hour
	retentionLag    = 24 * time.Hour
)

// accepted is when the tests' Messages are accepted. Postgres keeps
// microseconds, so it has none smaller.
var accepted = time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)

// TestIngestRoundDeletesMessagesOlderThanRetention follows R-18's vector on
// herald-api's side: a Message handed off, one in the Outbox and one Parked
// are kept a second before `retention`, and deleted, with their Deliveries,
// by `retention-lag` after it. The two that were never handed off leave a
// span and a log line each (R-138, R-139).
func TestIngestRoundDeletesMessagesOlderThanRetention(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	e := newEnv(t)
	app := e.application(t)
	app.endpoint(t)
	app.endpoint(t)
	handedOff := app.message(t)
	parked := app.message(t)
	waiting := app.message(t)
	_, err := e.ingest.HandOff(t.Context(), 10, accepted.Add(time.Second), func(context.Context, []ingest.OutboxMessage) (ingest.SendResult, error) {
		return ingest.SendResult{
			HandedOff: []uuid.UUID{handedOff.ID},
			Parked:    []ingest.ParkedMessage{{ID: parked.ID, Reason: "payload is not valid"}},
		}, nil
	})
	if err != nil {
		t.Fatalf("HandOff: %v", err)
	}
	var logs bytes.Buffer
	round := retention.NewIngestRound(e.ingest, retention.Config{TracerProvider: e.spans.Provider}, slog.New(slog.NewJSONHandler(&logs, nil)))

	deleted, err := round.RunOnce(t.Context(), accepted.Add(retentionPeriod-time.Second))
	if err != nil {
		t.Fatalf("RunOnce a second before retention: %v", err)
	}
	if diff := cmp.Diff(retention.Deleted{}, deleted); diff != "" {
		t.Errorf("deleted a second before retention (-want +got):\n%s", diff)
	}
	if got := len(e.tenantMessages(t, app)); got != 3 {
		t.Errorf("Messages kept a second before retention = %d, want 3", got)
	}

	deleted, err = round.RunOnce(t.Context(), accepted.Add(retentionPeriod+retentionLag))
	if err != nil {
		t.Fatalf("RunOnce retention-lag after retention: %v", err)
	}
	want := retention.Deleted{
		Messages:   3,
		Deliveries: 6,
		Unsent: []retention.UnsentMessage{
			{ID: parked.ID, TenantID: app.tenantID, ApplicationID: app.id, Deliveries: 2, Parked: true, ParkError: "payload is not valid"},
			{ID: waiting.ID, TenantID: app.tenantID, ApplicationID: app.id, Deliveries: 2},
		},
	}
	if diff := cmp.Diff(want, deleted); diff != "" {
		t.Errorf("deleted retention-lag after retention (-want +got):\n%s", diff)
	}
	if got := e.tenantMessages(t, app); len(got) != 0 {
		t.Errorf("Messages kept retention-lag after retention = %v, want none", got)
	}
	if got := e.ingestDeliveryCount(t); got != 0 {
		t.Errorf("Deliveries kept retention-lag after retention = %d, want 0", got)
	}

	rounds := e.spans.Named("retention.ingest")
	var counts []map[string]string
	for _, s := range rounds {
		counts = append(counts, s.Attributes)
	}
	wantCounts := []map[string]string{
		{"herald.deleted_messages": "0", "herald.deleted_deliveries": "0", "herald.outcome": "deleted", "herald.error": ""},
		{"herald.deleted_messages": "3", "herald.deleted_deliveries": "6", "herald.outcome": "deleted", "herald.error": ""},
	}
	if diff := cmp.Diff(wantCounts, counts); diff != "" {
		t.Errorf("round spans' attributes (-want +got):\n%s", diff)
	}
	var unsent []map[string]string
	for _, s := range e.spans.Named("retention.unsent_message") {
		if len(rounds) == 2 && s.Parent.SpanID() != rounds[1].Context.SpanID() {
			t.Errorf("span of Message %s is not a child of its round's", s.Attributes["herald.message_id"])
		}
		unsent = append(unsent, s.Attributes)
	}
	wantUnsent := []map[string]string{
		{
			"herald.tenant_id": app.tenantID.String(), "herald.application_id": app.id.String(), "herald.message_id": parked.ID.String(),
			"herald.delivery_count": "2", "herald.outcome": "deleted_parked", "herald.error": "payload is not valid",
		},
		{
			"herald.tenant_id": app.tenantID.String(), "herald.application_id": app.id.String(), "herald.message_id": waiting.ID.String(),
			"herald.delivery_count": "2", "herald.outcome": "deleted_in_outbox", "herald.error": "",
		},
	}
	if diff := cmp.Diff(wantUnsent, unsent); diff != "" {
		t.Errorf("unsent Messages' spans' attributes (-want +got):\n%s", diff)
	}

	wantLines := []map[string]any{
		{"level": "WARN", "msg": "message deleted before handoff", "message_id": parked.ID.String(), "tenant_id": app.tenantID.String(), "outcome": "deleted_parked", "error": "payload is not valid"},
		{"level": "WARN", "msg": "message deleted before handoff", "message_id": waiting.ID.String(), "tenant_id": app.tenantID.String(), "outcome": "deleted_in_outbox"},
	}
	if diff := cmp.Diff(wantLines, logLines(t, &logs, "message deleted before handoff")); diff != "" {
		t.Errorf("log lines (-want +got):\n%s", diff)
	}
}

// TestIngestRoundDeletesMoreThanOneGo deletes more Messages than one go
// takes: the round goes on until none older than retention is left.
func TestIngestRoundDeletesMoreThanOneGo(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	e := newEnv(t)
	app := e.application(t)
	for range 5 {
		app.message(t)
	}
	round := retention.NewIngestRound(e.ingest, retention.Config{TracerProvider: e.spans.Provider, MaxMessages: 2}, slog.New(slog.DiscardHandler))

	deleted, err := round.RunOnce(t.Context(), accepted.Add(retentionPeriod+time.Second))
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if deleted.Messages != 5 {
		t.Errorf("RunOnce deleted %d Messages, want 5", deleted.Messages)
	}
	if got := len(e.tenantMessages(t, app)); got != 0 {
		t.Errorf("Messages kept = %d, want 0", got)
	}
}

// TestDeliveryRoundDeletesMessagesOlderThanRetention follows R-18's vector
// on a dispatcher's side. The Message is handed off ten days after it was
// accepted, and one of its Deliveries is replayed when it is two days old:
// retention still counts from when it was accepted.
func TestDeliveryRoundDeletesMessagesOlderThanRetention(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	e := newEnv(t)
	stored := accepted.Add(10 * 24 * time.Hour)
	e.dispatcher(t, stored)
	app := e.application(t)
	app.endpoint(t)
	app.endpoint(t)
	app.message(t)
	relay := outbox.NewRelay(e.ingest, e.nc, outbox.Config{Subject: e.subject, TracerProvider: e.spans.Provider}, slog.New(slog.DiscardHandler))
	if n, _, err := relay.RunOnce(t.Context(), stored); err != nil || n != 1 {
		t.Fatalf("relay RunOnce = %d, %v; want 1 Message handed off", n, err)
	}
	leases, err := e.delivery.Claim(t.Context(), stored, 10)
	if err != nil || len(leases) != 2 {
		t.Fatalf("Claim = %d leases, %v; want 2", len(leases), err)
	}
	for _, l := range leases {
		if err := e.delivery.Record(t.Context(), l, delivery.Attempt{StartedAt: stored, StatusCode: 500}, delivery.Failed()); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	replayed := leases[0].Delivery
	if _, err := e.delivery.Replay(t.Context(), app.tenantID, replayed.ID, replayed.Endpoint.SigningSecrets, "", accepted.Add(2*24*time.Hour)); err != nil {
		t.Fatalf("Replay: %v", err)
	}
	round := retention.NewDeliveryRound(e.delivery, retention.Config{TracerProvider: e.spans.Provider}, slog.New(slog.DiscardHandler))

	deleted, err := round.RunOnce(t.Context(), accepted.Add(retentionPeriod-time.Second))
	if err != nil {
		t.Fatalf("RunOnce a second before retention: %v", err)
	}
	if diff := cmp.Diff(retention.Deleted{}, deleted); diff != "" {
		t.Errorf("deleted a second before retention (-want +got):\n%s", diff)
	}
	if got := e.attemptCount(t, leases); got != 2 {
		t.Errorf("Attempts kept a second before retention = %d, want 2", got)
	}

	deleted, err = round.RunOnce(t.Context(), accepted.Add(retentionPeriod+retentionLag))
	if err != nil {
		t.Fatalf("RunOnce retention-lag after retention: %v", err)
	}
	if diff := cmp.Diff(retention.Deleted{Messages: 1, Deliveries: 2, Attempts: 2}, deleted); diff != "" {
		t.Errorf("deleted retention-lag after retention (-want +got):\n%s", diff)
	}
	for _, l := range leases {
		if _, err := e.delivery.Delivery(t.Context(), l.Delivery.ID); !errors.Is(err, delivery.ErrNotFound) {
			t.Errorf("Delivery(%s) after retention: error = %v, want ErrNotFound", l.Delivery.ID, err)
		}
	}
	if got := e.attemptCount(t, leases); got != 0 {
		t.Errorf("Attempts kept retention-lag after retention = %d, want 0", got)
	}

	var counts []map[string]string
	for _, s := range e.spans.Named("retention.delivery") {
		counts = append(counts, s.Attributes)
	}
	wantCounts := []map[string]string{
		{"herald.deleted_messages": "0", "herald.deleted_deliveries": "0", "herald.deleted_attempts": "0", "herald.outcome": "deleted", "herald.error": ""},
		{"herald.deleted_messages": "1", "herald.deleted_deliveries": "2", "herald.deleted_attempts": "2", "herald.outcome": "deleted", "herald.error": ""},
	}
	if diff := cmp.Diff(wantCounts, counts); diff != "" {
		t.Errorf("round spans' attributes (-want +got):\n%s", diff)
	}
}

// TestDeliveryRoundCountsFromStorageWithoutAcceptance stores a Batch from a
// relay that predates carrying when its Messages were accepted: retention
// counts from when the dispatcher stored it, which is later.
func TestDeliveryRoundCountsFromStorageWithoutAcceptance(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	e := newEnv(t)
	stored := accepted.Add(10 * 24 * time.Hour)
	e.dispatcher(t, stored)
	messageID := uuid.NewV7()
	e.sendBatch(t, &handoffv1.Batch{Messages: []*handoffv1.Message{{
		Id:        messageID.String(),
		TenantId:  uuid.NewV7().String(),
		EventType: "invoice.paid",
		Payload:   []byte(`{}`),
		Deliveries: []*handoffv1.Delivery{{
			Id: uuid.NewV7().String(),
			Endpoint: &handoffv1.Endpoint{
				Id:             uuid.NewV7().String(),
				Url:            "https://example.com/webhooks",
				SigningSecrets: []*handoffv1.SigningSecret{{Ciphertext: []byte("secret")}},
			},
		}},
	}}})
	round := retention.NewDeliveryRound(e.delivery, retention.Config{TracerProvider: e.spans.Provider}, slog.New(slog.DiscardHandler))

	for _, tt := range []struct {
		name string
		now  time.Time
		want int
	}{
		{"retention after its creation would have been", accepted.Add(retentionPeriod + time.Second), 0},
		{"a second before retention after it was stored", stored.Add(retentionPeriod - time.Second), 0},
		{"a second after retention after it was stored", stored.Add(retentionPeriod + time.Second), 1},
	} {
		deleted, err := round.RunOnce(t.Context(), tt.now)
		if err != nil {
			t.Fatalf("%s: RunOnce: %v", tt.name, err)
		}
		if deleted.Messages != tt.want {
			t.Errorf("%s: deleted %d Messages, want %d", tt.name, deleted.Messages, tt.want)
		}
	}
}

// TestFailedRoundLeavesAFailedSpan runs a round whose database is gone.
func TestFailedRoundLeavesAFailedSpan(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	for _, tt := range []struct {
		span  string
		round func(*env) *retention.Round
	}{
		{"retention.ingest", func(e *env) *retention.Round {
			return retention.NewIngestRound(e.ingest, retention.Config{TracerProvider: e.spans.Provider}, slog.New(slog.DiscardHandler))
		}},
		{"retention.delivery", func(e *env) *retention.Round {
			return retention.NewDeliveryRound(e.delivery, retention.Config{TracerProvider: e.spans.Provider}, slog.New(slog.DiscardHandler))
		}},
	} {
		t.Run(tt.span, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			round := tt.round(e)
			e.pool.Close()

			if _, err := round.RunOnce(t.Context(), accepted); err == nil {
				t.Error("RunOnce on a closed pool succeeded, want an error")
			}
			spans := e.spans.Named(tt.span)
			if len(spans) != 1 {
				t.Fatalf("%d %s spans, want 1", len(spans), tt.span)
			}
			if got := spans[0].Attributes["herald.outcome"]; got != "failed" {
				t.Errorf("outcome = %q, want failed", got)
			}
			if spans[0].Attributes["herald.error"] == "" {
				t.Error("error is empty, want why the round failed")
			}
		})
	}
}

// env is both services' databases, as one Postgres database holds them, and
// a NATS connection for the handoff.
type env struct {
	ingest   *ingest.Store
	delivery *delivery.Store
	pool     *pgxpool.Pool
	nc       *nats.Conn
	subject  string
	spans    *telemetrytest.Recorder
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

// dispatcher subscribes a dispatcher's intake, whose clock reads stored, to
// the test's subject until t finishes.
func (e *env) dispatcher(t *testing.T, stored time.Time) {
	t.Helper()
	nc := natstest.Connect(t)
	in := delivery.NewIntake(e.delivery, func() time.Time { return stored }, e.spans.Provider, slog.New(slog.DiscardHandler))
	sub, err := in.Subscribe(context.WithoutCancel(t.Context()), nc, e.subject, "dispatchers")
	if err != nil {
		t.Fatalf("subscribe intake: %v", err)
	}
	t.Cleanup(func() { _ = sub.Unsubscribe() })
}

// sendBatch sends batch to the dispatcher as a relay would, and fails t
// unless it is committed.
func (e *env) sendBatch(t *testing.T, batch *handoffv1.Batch) {
	t.Helper()
	data, err := proto.Marshal(batch)
	if err != nil {
		t.Fatalf("encode batch: %v", err)
	}
	resp, err := e.nc.Request(e.subject, data, 10*time.Second)
	if err != nil {
		t.Fatalf("send batch: %v", err)
	}
	var reply handoffv1.BatchReply
	if err := proto.Unmarshal(resp.Data, &reply); err != nil || !reply.GetCommitted() {
		t.Fatalf("batch reply = %v, %v; want committed", &reply, err)
	}
}

// tenantMessages returns where each of a's Tenant's Messages is, whatever
// its age.
func (e *env) tenantMessages(t *testing.T, a app) []ingest.MessageStatus {
	t.Helper()
	got, err := e.ingest.TenantMessages(t.Context(), a.tenantID)
	if err != nil {
		t.Fatalf("TenantMessages: %v", err)
	}
	return got
}

// ingestDeliveryCount counts the Deliveries herald-api holds. herald-api has
// no read of Deliveries without their Message's Tenant, so the test reads
// the table.
func (e *env) ingestDeliveryCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(t.Context(), "SELECT count(*) FROM ingest.deliveries").Scan(&n); err != nil {
		t.Fatalf("count deliveries: %v", err)
	}
	return n
}

// attemptCount counts the Attempts the dispatcher holds for the leases'
// Deliveries.
func (e *env) attemptCount(t *testing.T, leases []delivery.Lease) int {
	t.Helper()
	n := 0
	for _, l := range leases {
		attempts, err := e.delivery.Attempts(t.Context(), l.Delivery.ID)
		if err != nil {
			t.Fatalf("Attempts: %v", err)
		}
		n += len(attempts)
	}
	return n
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

// endpoint creates an Endpoint of the Application that takes every Event
// type.
func (a app) endpoint(t *testing.T) {
	t.Helper()
	id := uuid.New()
	_, err := a.store.CreateEndpoint(t.Context(), ingest.NewEndpoint{
		ID:                      id,
		TenantID:                a.tenantID,
		ApplicationID:           a.id,
		URL:                     "https://example.com/webhooks",
		SigningSecretCiphertext: []byte("ciphertext-" + id.String()),
	})
	if err != nil {
		t.Fatalf("CreateEndpoint: %v", err)
	}
}

// message accepts a Message for the Application at accepted.
func (a app) message(t *testing.T) ingest.Message {
	t.Helper()
	et, err := eventtype.ParseEventType("invoice.paid")
	if err != nil {
		t.Fatalf("parse event type: %v", err)
	}
	msg, _, err := a.store.CreateMessage(t.Context(), ingest.NewMessage{
		TenantID:      a.tenantID,
		ApplicationID: a.id,
		EventType:     et,
		Payload:       []byte(`{"invoice": 42}`),
	}, accepted)
	if err != nil {
		t.Fatalf("CreateMessage: %v", err)
	}
	return msg
}

// logLines returns the JSON log lines in logs with the message msg, without
// their time.
func logLines(t *testing.T, logs *bytes.Buffer, msg string) []map[string]any {
	t.Helper()
	var lines []map[string]any
	dec := json.NewDecoder(logs)
	for dec.More() {
		var line map[string]any
		if err := dec.Decode(&line); err != nil {
			t.Fatalf("decode log line: %v", err)
		}
		if line["msg"] != msg {
			continue
		}
		delete(line, "time")
		lines = append(lines, line)
	}
	return lines
}
