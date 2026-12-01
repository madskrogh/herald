package deliveryread_test

import (
	"errors"
	"testing"
	"uuid"

	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"

	"github.com/madskrogh/herald/internal/deliveryread"
	readv1 "github.com/madskrogh/herald/internal/gen/herald/read/v1"
	"github.com/madskrogh/herald/internal/natstest"
	"github.com/madskrogh/herald/internal/testmain"
)

func TestMain(m *testing.M) {
	testmain.Run(m, natstest.Start)
}

// respond answers each request on subject with reply, until t finishes.
func respond(t *testing.T, nc *nats.Conn, subject string, reply proto.Message) {
	t.Helper()
	data, err := proto.Marshal(reply)
	if err != nil {
		t.Fatalf("encode reply: %v", err)
	}
	sub, err := nc.Subscribe(subject, func(m *nats.Msg) { _ = m.Respond(data) })
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	t.Cleanup(func() { _ = sub.Unsubscribe() })
	if err := nc.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
}

// TestClientTreatsAnyReplyButReadAsUnavailable checks that a dispatcher's
// reply that isn't an explicit read, such as an empty one from a dispatcher
// that predates a field, fails the call (R-129) rather than listing nothing.
func TestClientTreatsAnyReplyButReadAsUnavailable(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	nc := natstest.Connect(t)
	subjects := deliveryread.Subjects{Deliveries: natstest.Subject(t), Attempts: natstest.Subject(t)}
	c := deliveryread.NewClient(nc, subjects)
	id := uuid.NewV7()

	t.Run("no dispatcher", func(t *testing.T) {
		t.Parallel()
		if _, err := c.Deliveries(t.Context(), id, id, uuid.UUID{}, 10); !errors.Is(err, deliveryread.ErrUnavailable) {
			t.Errorf("Deliveries with no dispatcher: error = %v, want ErrUnavailable", err)
		}
	})

	respond(t, nc, subjects.Deliveries, &readv1.ListDeliveriesReply{})
	respond(t, nc, subjects.Attempts, &readv1.ListAttemptsReply{NotFound: true})
	t.Run("an empty reply", func(t *testing.T) {
		t.Parallel()
		if _, err := c.Deliveries(t.Context(), id, id, uuid.UUID{}, 10); !errors.Is(err, deliveryread.ErrUnavailable) {
			t.Errorf("Deliveries with an empty reply: error = %v, want ErrUnavailable", err)
		}
	})
	t.Run("a Delivery that isn't found", func(t *testing.T) {
		t.Parallel()
		if _, err := c.Attempts(t.Context(), id, id, 0, 0, 10); !errors.Is(err, deliveryread.ErrNotFound) {
			t.Errorf("Attempts with a not_found reply: error = %v, want ErrNotFound", err)
		}
	})
}
