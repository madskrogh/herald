package tenantapi_test

import (
	"context"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/google/go-cmp/cmp"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/testing/protocmp"

	tenantv1 "github.com/madskrogh/herald/internal/gen/herald/tenant/v1"
	"github.com/madskrogh/herald/internal/ingest"
)

// TestGetMessage gets a Message as it was created (R-120).
func TestGetMessage(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	a := newAPI(t)
	key := a.newTenant(t, "Acme")

	for _, tr := range transports {
		t.Run(tr.name, func(t *testing.T) {
			t.Parallel()
			var application tenantv1.CreateApplicationResponse
			tr.mustInvoke(t, a, key, createApplication("Customer A"), &application)
			applicationID := application.GetApplication().GetId()
			tr.mustInvoke(t, a, key, createEndpoint(applicationID, "https://example.com/hook", nil), nil)
			var created tenantv1.CreateMessageResponse
			tr.mustInvoke(t, a, key, createMessage(applicationID, "invoice.paid", payload, ""), &created)

			var got tenantv1.GetMessageResponse
			tr.mustInvoke(t, a, key, getMessage(created.GetMessage().GetId()), &got)
			want := &tenantv1.Message{
				Id:            created.GetMessage().GetId(),
				ApplicationId: applicationID,
				EventType:     "invoice.paid",
				Payload:       payload,
				CreatedAt:     created.GetMessage().GetCreatedAt(),
				Status:        "outbox",
			}
			if diff := cmp.Diff(want, got.GetMessage(), protocmp.Transform()); diff != "" {
				t.Errorf("GetMessage (-want +got):\n%s", diff)
			}

			// R-23: a Message that doesn't exist.
			if code := tr.invoke(t, a, "Bearer "+key, getMessage("0193a1b2-0000-7000-8000-000000000000"), nil); code != codes.NotFound {
				t.Errorf("GetMessage of a Message that doesn't exist: code = %s, want NotFound", code)
			}
		})
	}
}

// TestParkedMessageHidesTheDispatchersError checks R-122: a Parked
// Message's response leaves out the error the dispatcher gave.
func TestParkedMessageHidesTheDispatchersError(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	a := newAPI(t)
	key := a.newTenant(t, "Acme")
	var application tenantv1.CreateApplicationResponse
	setup.mustInvoke(t, a, key, createApplication("Customer A"), &application)
	applicationID := application.GetApplication().GetId()
	setup.mustInvoke(t, a, key, createEndpoint(applicationID, "https://example.com/hook", nil), nil)
	var created tenantv1.CreateMessageResponse
	setup.mustInvoke(t, a, key, createMessage(applicationID, "invoice.paid", payload, ""), &created)
	id := created.GetMessage().GetId()
	a.handOff(t, nil, []string{id})

	// Over REST, so the search covers every field's JSON name and value,
	// including any the protos don't decode.
	parts := []string{parkError, "SQLSTATE", "park_error", "parked_at"}
	found := func(c call) []string {
		t.Helper()
		code, body := doREST(t, a, "Bearer "+key, c)
		if code != codes.OK {
			t.Fatalf("%s: %s, want OK", c.grpcMethod, code)
		}
		var held []string
		for _, part := range parts {
			if strings.Contains(string(body), part) {
				held = append(held, part)
			}
		}
		return held
	}
	for _, c := range []call{getMessage(id), listMessages(applicationID, 0, "")} {
		if held := found(c); len(held) != 0 {
			t.Errorf("%s: response holds %q", c.grpcMethod, held)
		}
	}

	// Positive control: a Message whose payload holds every part, under
	// another Application, so the search finds each one where it is there.
	var other tenantv1.CreateApplicationResponse
	setup.mustInvoke(t, a, key, createApplication("Customer B"), &other)
	control := `{"park_error": ` + jsonString(parkError) + `, "parked_at": null}`
	var echoed tenantv1.CreateMessageResponse
	setup.mustInvoke(t, a, key, createMessage(other.GetApplication().GetId(), "invoice.paid", control, ""), &echoed)
	if diff := cmp.Diff(parts, found(getMessage(echoed.GetMessage().GetId()))); diff != "" {
		t.Errorf("search of a response that holds every part (-want +got):\n%s", diff)
	}
}

// TestMessageStatus checks R-121's vector: where each Message is, as get,
// list and create return it.
func TestMessageStatus(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	a := newAPI(t)
	key := a.newTenant(t, "Acme")
	var application tenantv1.CreateApplicationResponse
	setup.mustInvoke(t, a, key, createApplication("Customer A"), &application)
	applicationID := application.GetApplication().GetId()
	setup.mustInvoke(t, a, key, createEndpoint(applicationID, "https://example.com/hook", []string{"invoice.*"}), nil)

	create := func(eventType string) (id, status string) {
		t.Helper()
		var created tenantv1.CreateMessageResponse
		setup.mustInvoke(t, a, key, createMessage(applicationID, eventType, payload, ""), &created)
		return created.GetMessage().GetId(), created.GetMessage().GetStatus()
	}

	// Each case's Message is put where the vector's row says, by the same
	// operations the relay and an operator use.
	inOutbox, createdStatus := create("invoice.paid")
	if createdStatus != "outbox" {
		t.Errorf("CreateMessage with a matching Endpoint: status = %q, want %q", createdStatus, "outbox")
	}
	unmatched, createdStatus := create("user.created")
	if createdStatus != "handed_off" {
		t.Errorf("CreateMessage with no matching Endpoint: status = %q, want %q", createdStatus, "handed_off")
	}
	handedOff, _ := create("invoice.paid")
	parked, _ := create("invoice.paid")
	unparked, _ := create("invoice.paid")
	a.handOff(t, []string{handedOff}, []string{parked, unparked})
	if err := a.store.UnparkMessage(t.Context(), uuid.MustParse(unparked)); err != nil {
		t.Fatalf("UnparkMessage: %v", err)
	}

	want := map[string]string{
		inOutbox:  "outbox",
		unmatched: "handed_off",
		handedOff: "handed_off",
		parked:    "parked",
		unparked:  "outbox",
	}
	for _, tr := range transports {
		t.Run(tr.name, func(t *testing.T) {
			t.Parallel()
			for id, status := range want {
				var got tenantv1.GetMessageResponse
				tr.mustInvoke(t, a, key, getMessage(id), &got)
				if got.GetMessage().GetStatus() != status {
					t.Errorf("GetMessage(%s): status = %q, want %q", id, got.GetMessage().GetStatus(), status)
				}
			}
			var page tenantv1.ListMessagesResponse
			tr.mustInvoke(t, a, key, listMessages(applicationID, 0, ""), &page)
			listed := make(map[string]string)
			for _, msg := range page.GetMessages() {
				listed[msg.GetId()] = msg.GetStatus()
			}
			if diff := cmp.Diff(want, listed); diff != "" {
				t.Errorf("ListMessages statuses by ID (-want +got):\n%s", diff)
			}
		})
	}
}

// TestListMessages checks R-123's vector: an Application's Messages, newest
// first, in pages.
func TestListMessages(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	a := newAPI(t)
	key := a.newTenant(t, "Acme")
	newApplication := func(name string) string {
		t.Helper()
		var application tenantv1.CreateApplicationResponse
		setup.mustInvoke(t, a, key, createApplication(name), &application)
		return application.GetApplication().GetId()
	}
	first, second := newApplication("Customer A"), newApplication("Customer B")
	// The Event type names the Message: A, B and C under the first
	// Application, in the order they were created, and D under the second.
	for _, m := range []struct{ application, eventType string }{
		{first, "message.a"}, {first, "message.b"}, {first, "message.c"}, {second, "message.d"},
	} {
		setup.mustInvoke(t, a, key, createMessage(m.application, m.eventType, payload, ""), nil)
	}

	for _, tr := range transports {
		t.Run(tr.name, func(t *testing.T) {
			t.Parallel()

			t.Run("in pages, newest first", func(t *testing.T) {
				t.Parallel()
				var page1 tenantv1.ListMessagesResponse
				tr.mustInvoke(t, a, key, listMessages(first, 2, ""), &page1)
				if page1.GetNextPageToken() == "" {
					t.Fatal("first page has no next_page_token")
				}
				var page2 tenantv1.ListMessagesResponse
				tr.mustInvoke(t, a, key, listMessages(first, 2, page1.GetNextPageToken()), &page2)
				if page2.GetNextPageToken() != "" {
					t.Errorf("last page has next_page_token %q, want none", page2.GetNextPageToken())
				}
				got := [][]string{eventTypes(&page1), eventTypes(&page2)}
				want := [][]string{{"message.c", "message.b"}, {"message.a"}}
				if diff := cmp.Diff(want, got); diff != "" {
					t.Errorf("pages of Event types (-want +got):\n%s", diff)
				}
			})

			// R-63: a token in the form Herald issues starts the page below
			// its ID, even the nil UUID, below which there is nothing.
			t.Run("a token for the nil UUID is the end of the list", func(t *testing.T) {
				t.Parallel()
				var page tenantv1.ListMessagesResponse
				tr.mustInvoke(t, a, key, listMessages(first, 0, "AAAAAAAAAAAAAAAAAAAAAA"), &page)
				if got := eventTypes(&page); len(got) != 0 {
					t.Errorf("Event types = %q, want none", got)
				}
				if page.GetNextPageToken() != "" {
					t.Errorf("next_page_token = %q, want none", page.GetNextPageToken())
				}
			})

			// R-125: a listed Message's payload is empty; get returns it.
			t.Run("without payloads", func(t *testing.T) {
				t.Parallel()
				var page tenantv1.ListMessagesResponse
				tr.mustInvoke(t, a, key, listMessages(first, 0, ""), &page)
				for _, msg := range page.GetMessages() {
					if msg.GetPayload() != "" {
						t.Errorf("listed Message %s: payload = %q, want empty", msg.GetId(), msg.GetPayload())
					}
				}
				if len(page.GetMessages()) == 0 {
					t.Fatal("list returned no Messages")
				}
				var got tenantv1.GetMessageResponse
				tr.mustInvoke(t, a, key, getMessage(page.GetMessages()[0].GetId()), &got)
				if got.GetMessage().GetPayload() != payload {
					t.Errorf("GetMessage: payload = %q, want %q", got.GetMessage().GetPayload(), payload)
				}
			})

			t.Run("only the Application's own", func(t *testing.T) {
				t.Parallel()
				var page tenantv1.ListMessagesResponse
				tr.mustInvoke(t, a, key, listMessages(first, 0, ""), &page)
				want := []string{"message.c", "message.b", "message.a"}
				if diff := cmp.Diff(want, eventTypes(&page)); diff != "" {
					t.Errorf("Event types (-want +got):\n%s", diff)
				}
				if page.GetNextPageToken() != "" {
					t.Errorf("next_page_token = %q, want none", page.GetNextPageToken())
				}
			})
		})
	}
}

func eventTypes(page *tenantv1.ListMessagesResponse) []string {
	var types []string
	for _, msg := range page.GetMessages() {
		types = append(types, msg.GetEventType())
	}
	return types
}

// handOff runs one round of the relay's handoff, handing off the Messages
// with the IDs in handedOff and parking those in parked. Any other Message
// stays in the outbox.
func (a *api) handOff(t *testing.T, handedOff, parked []string) {
	t.Helper()
	var result ingest.SendResult
	for _, id := range handedOff {
		result.HandedOff = append(result.HandedOff, uuid.MustParse(id))
	}
	for _, id := range parked {
		result.Parked = append(result.Parked, ingest.ParkedMessage{ID: uuid.MustParse(id), Reason: parkError})
	}
	_, err := a.store.HandOff(t.Context(), 100, time.Now(), func(context.Context, []ingest.OutboxMessage) (ingest.SendResult, error) {
		return result, nil
	})
	if err != nil {
		t.Fatalf("HandOff: %v", err)
	}
}

// parkError is the dispatcher's error the tests park Messages with.
const parkError = "ERROR: value too long for type character varying (SQLSTATE 22001)"
