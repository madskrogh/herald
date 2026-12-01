package scenario

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"
	"uuid"

	"github.com/madskrogh/herald/internal/e2e"
)

// deliveryAPI is the Tenant API's list calls (R-126, R-127) that the
// harness reads where a run left its Deliveries and Attempts through.
type deliveryAPI interface {
	ListDeliveries(ctx context.Context, messageID uuid.UUID) ([]e2e.Delivery, error)
	ListAttempts(ctx context.Context, deliveryID uuid.UUID) ([]e2e.RecordedAttempt, error)
}

// readInterval is how often the harness asks the Tenant API again while it
// waits for Deliveries to finish or for a dispatcher to answer.
const readInterval = 100 * time.Millisecond

// retryUnavailable calls read until it returns something but a 503, which
// R-129 gives a call no dispatcher answers, as while one restarts, or until
// ctx ends. Any other error ends it.
func retryUnavailable[T any](ctx context.Context, interval time.Duration, read func() (T, error)) (T, error) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		v, err := read()
		var status *e2e.StatusError
		if !errors.As(err, &status) || status.Code != http.StatusServiceUnavailable {
			return v, err
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return v, fmt.Errorf("waiting for a dispatcher to answer: %w", errors.Join(err, context.Cause(ctx)))
		}
	}
}

// waitFinished waits until the Tenant API lists Deliveries for the Message
// and none is pending, and returns them. It asks again while the Message has
// none, and while no dispatcher answers.
func waitFinished(ctx context.Context, api deliveryAPI, messageID uuid.UUID, interval time.Duration) ([]e2e.Delivery, error) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		deliveries, err := retryUnavailable(ctx, interval, func() ([]e2e.Delivery, error) {
			return api.ListDeliveries(ctx, messageID)
		})
		if err != nil {
			return deliveries, fmt.Errorf("message %s: list its Deliveries: %w", messageID, err)
		}
		if len(deliveries) > 0 && !slices.ContainsFunc(deliveries, func(d e2e.Delivery) bool { return d.State == e2e.StatePending }) {
			return deliveries, nil
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return deliveries, fmt.Errorf("message %s: %d Deliveries, waiting for all to finish: %w", messageID, len(deliveries), context.Cause(ctx))
		}
	}
}

// countRecorded returns how many Attempts Herald recorded for the Delivery,
// as the Tenant API lists them.
func countRecorded(ctx context.Context, api deliveryAPI, deliveryID uuid.UUID, interval time.Duration) (int, error) {
	attempts, err := retryUnavailable(ctx, interval, func() ([]e2e.RecordedAttempt, error) {
		return api.ListAttempts(ctx, deliveryID)
	})
	if err != nil {
		return 0, fmt.Errorf("delivery %s: list its Attempts: %w", deliveryID, err)
	}
	return len(attempts), nil
}
