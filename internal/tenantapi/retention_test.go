package tenantapi_test

import (
	"testing"
	"time"

	"google.golang.org/grpc/codes"

	"github.com/madskrogh/herald/internal/delivery"
	tenantv1 "github.com/madskrogh/herald/internal/gen/herald/tenant/v1"
)

// retention is the spec's `retention`, written out rather than taken from the
// code it checks.
const retention = 30 * 24 * time.Hour

// TestAMessageOlderThanRetentionIsGone reads a handed-off Message, and its
// Delivery and Attempts, a second either side of `retention`, while both
// services still hold it (R-137). Nothing is deleted here: the API answers by
// the Message's age alone.
func TestAMessageOlderThanRetentionIsGone(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration")
	}
	tests := []struct {
		name string
		age  time.Duration
		// gone is whether the API answers as for a Message that doesn't
		// exist.
		gone bool
	}{
		{"retention less 1 s", retention - time.Second, false},
		{"retention plus 1 s", retention + time.Second, true},
		{"retention plus 20 days", retention + 20*24*time.Hour, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			a := newAPI(t)
			d := a.startDispatcher(t)
			key := a.newTenant(t, "Acme")
			deliveryID, messageID := handedOff(t, a, key)
			d.finish(t, deliveryID, delivery.Attempt{StartedAt: time.Now(), StatusCode: 500}, delivery.Failed())
			var msg tenantv1.GetMessageResponse
			setup.mustInvoke(t, a, key, getMessage(messageID), &msg)
			applicationID := msg.GetMessage().GetApplicationId()
			// The API's clock reads the Message's creation plus the age,
			// give or take how long the calls below take.
			a.clockOffset.Store(int64(msg.GetMessage().GetCreatedAt().AsTime().Add(tt.age).Sub(time.Now())))

			wantRead := codes.OK
			if tt.gone {
				wantRead = codes.NotFound
			}
			// Kept, a replay is refused by R-136, with too little retention
			// left.
			wantReplay := codes.FailedPrecondition
			if tt.gone {
				wantReplay = codes.NotFound
			}
			for _, tr := range transports {
				for _, c := range []struct {
					name string
					call call
					want codes.Code
				}{
					{"get Message", getMessage(messageID), wantRead},
					{"list its Deliveries", listDeliveries(messageID, 0, ""), wantRead},
					{"list its Delivery's Attempts", listAttempts(deliveryID, 0, ""), wantRead},
					{"replay its Delivery", replayDelivery(deliveryID), wantReplay},
				} {
					if code := tr.invoke(t, a, "Bearer "+key, c.call, nil); code != c.want {
						t.Errorf("%s: %s of a Message %s old: code = %s, want %s", tr.name, c.name, tt.age, code, c.want)
					}
				}
				var listed tenantv1.ListMessagesResponse
				tr.mustInvoke(t, a, key, listMessages(applicationID, 0, ""), &listed)
				want := 1
				if tt.gone {
					want = 0
				}
				if got := len(listed.GetMessages()); got != want {
					t.Errorf("%s: list Messages of a Message %s old lists %d, want %d", tr.name, tt.age, got, want)
				}
			}
		})
	}
}
