package scenario

import (
	"context"
	"errors"
	"fmt"
	"maps"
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
func retryUnavailable[T any](ctx context.Context, read func() (T, error)) (T, error) {
	tick := time.NewTicker(readInterval)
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
func waitFinished(ctx context.Context, api deliveryAPI, messageID uuid.UUID) ([]e2e.Delivery, error) {
	tick := time.NewTicker(readInterval)
	defer tick.Stop()
	for {
		deliveries, err := retryUnavailable(ctx, func() ([]e2e.Delivery, error) {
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
func countRecorded(ctx context.Context, api deliveryAPI, deliveryID uuid.UUID) (int, error) {
	attempts, err := retryUnavailable(ctx, func() ([]e2e.RecordedAttempt, error) {
		return api.ListAttempts(ctx, deliveryID)
	})
	if err != nil {
		return 0, fmt.Errorf("delivery %s: list its Attempts: %w", deliveryID, err)
	}
	return len(attempts), nil
}

// FinalState is where a run left its Messages and Deliveries.
type FinalState struct {
	// Messages are every Message of the run's Applications, with the status
	// the Tenant API gives each.
	Messages []MessageStatus
	// Deliveries are every Delivery of those Messages, in Postgres.
	Deliveries []e2e.Delivery
}

// MessageStatus is a Message's ID and the status the Tenant API gives it:
// outbox, handed_off or parked (R-121).
type MessageStatus struct {
	ID     uuid.UUID
	Status string
}

// finalState reads where a finished run left its Messages and Deliveries:
// the Messages of each of its Applications, and their Deliveries, through
// the Tenant API. The run's Tenant is new and creates every Application
// itself, so its Applications' Messages are every Message it has.
func finalState(ctx context.Context, obs Observations) (FinalState, error) {
	var state FinalState
	for _, name := range slices.Sorted(maps.Keys(obs.ApplicationIDs)) {
		messages, err := obs.Tenant.ListMessages(ctx, obs.ApplicationIDs[name], 0)
		if err != nil {
			return FinalState{}, fmt.Errorf("list the messages of application %s: %w", name, err)
		}
		for _, m := range messages {
			id, err := uuid.Parse(m.ID)
			if err != nil {
				return FinalState{}, fmt.Errorf("application %s: message ID %q: %w", name, m.ID, err)
			}
			state.Messages = append(state.Messages, MessageStatus{ID: id, Status: m.Status})
		}
	}
	// A Message listed more than once is read once, so that CheckFinalState
	// reports the repeat rather than duplicate Deliveries.
	read := map[uuid.UUID]bool{}
	for _, m := range state.Messages {
		if read[m.ID] {
			continue
		}
		read[m.ID] = true
		// No phase is running, so a 503 here is a dispatcher still coming
		// back from a restart: asked again, as in the phases.
		deliveries, err := retryUnavailable(ctx, func() ([]e2e.Delivery, error) {
			return obs.Tenant.ListDeliveries(ctx, m.ID)
		})
		if err != nil {
			return FinalState{}, fmt.Errorf("list the deliveries of message %s: %w", m.ID, err)
		}
		state.Deliveries = append(state.Deliveries, deliveries...)
	}
	return state, nil
}

// goroutines reads service's goroutine profile.
func goroutines(ctx context.Context, stack *e2e.Stack, service string) (Goroutines, error) {
	profile, err := stack.GoroutineProfile(ctx, service)
	if err != nil {
		return nil, err
	}
	g, err := ParseGoroutines(profile)
	if err != nil {
		return nil, fmt.Errorf("goroutine profile of %s: %w", service, err)
	}
	return g, nil
}
