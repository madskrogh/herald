package scenario

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"uuid"

	"github.com/madskrogh/herald/internal/e2e"
	"github.com/madskrogh/herald/internal/endpointtest"
)

// The rules CheckFinalState checks, in the order it reports them.
const (
	ruleFinalState = "final state"
	ruleOutbox     = "outbox"
	ruleDuplicates = "duplicates"
)

var finalStateRules = []string{ruleFinalState, ruleOutbox, ruleDuplicates}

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

// CheckFinalState checks the requirements that show in where a run left its
// Messages and Deliveries, once every phase has finished, one rule each:
//
//   - final state: R-7, R-9, R-12 and R-13, against the last Attempt each
//     Delivery's Endpoint received;
//   - outbox: R-1 and R-59, given that the scenario sends no Message a
//     dispatcher refuses, so none may be parked, read in the status the
//     Tenant API gives each Message, which R-121 holds to its three values,
//     and with every Message the scenario sent listed (R-123);
//   - duplicates: R-38, R-1's one Delivery per matching Endpoint, and no
//     Message listed twice (R-24).
//
// Each rule also fails when the run gives it nothing to check.
func CheckFinalState(obs Observations, state FinalState) []Violation {
	obs.Deliveries = state.Deliveries
	e := newEdge(obs)
	add, nothing := e.add, e.nothingToCheck

	if len(state.Deliveries) == 0 {
		nothing(ruleFinalState, "Deliveries listed by the Tenant API")
	}
	for _, d := range state.Deliveries {
		k := deliveryKey{e.names[d.MessageID], obs.EndpointIDs[d.EndpointID]}
		if d.State != e2e.StateSucceeded && d.State != e2e.StateFailed {
			add(ruleFinalState, k.String(), fmt.Sprintf("Delivery %s is %s, want succeeded or failed", d.ID, d.State))
			continue
		}
		attempts := e.delivery(k).attempts
		if len(attempts) == 0 {
			add(ruleFinalState, k.String(), fmt.Sprintf("Delivery %s is %s, but its Endpoint received no Attempt", d.ID, d.State))
			continue
		}
		last := attempts[len(attempts)-1]
		if succeeded := d.State == e2e.StateSucceeded; succeeded != answeredInTime(last) {
			add(ruleFinalState, k.String(), fmt.Sprintf("Delivery %s is %s, but its last Attempt was answered %s after %v", d.ID, d.State, last.Answer, last.AnsweredAt.Sub(last.ReceivedAt)))
		}
	}

	// sentBy maps each Message ID Herald returned to the names of the
	// Messages it was returned for.
	sentBy := map[uuid.UUID][]string{}
	for _, phase := range obs.Scenario.Phases {
		for _, m := range phase.Messages {
			if sent, ok := obs.Sent[m.Name]; ok && sent.Status == 0 {
				sentBy[sent.ID] = append(sentBy[sent.ID], m.Name)
			}
		}
	}
	if len(state.Messages) == 0 {
		nothing(ruleOutbox, "Messages listed by the Tenant API")
		nothing(ruleDuplicates, "Messages listed by the Tenant API")
	}
	listed := map[uuid.UUID]bool{}
	for _, m := range state.Messages {
		subject := m.ID.String()
		if names := sentBy[m.ID]; len(names) > 0 {
			subject = names[0]
		}
		if listed[m.ID] {
			add(ruleDuplicates, subject, fmt.Sprintf("Message %s is listed more than once", m.ID))
			continue
		}
		listed[m.ID] = true
		switch m.Status {
		case "parked":
			add(ruleOutbox, subject, fmt.Sprintf("Message %s is Parked, though the scenario sends none that a dispatcher rejects", m.ID))
		case "outbox":
			add(ruleOutbox, subject, fmt.Sprintf("Message %s is still in the Outbox", m.ID))
		case "handed_off":
		default:
			add(ruleOutbox, subject, fmt.Sprintf("Message %s has status %q, which R-121 doesn't name", m.ID, m.Status))
		}
		if len(sentBy[m.ID]) == 0 {
			add(ruleDuplicates, subject, "a Message the scenario didn't send")
		}
	}
	for id, names := range sentBy {
		if !listed[id] {
			add(ruleOutbox, names[0], fmt.Sprintf("Message %s isn't listed by the Tenant API", id))
		}
	}

	for _, r := range keyedRepeats(obs) {
		sent, origSent := obs.Sent[r.repeat.Name], obs.Sent[r.original.Name]
		if r.sameRequest() && sent.ID != origSent.ID {
			add(ruleDuplicates, r.repeat.Name, fmt.Sprintf("sent again with %s's Idempotency-Key, it created Message %s rather than returning %s", r.original.Name, sent.ID, origSent.ID))
		}
	}

	// count is how many Deliveries Herald stored for each Message and
	// Endpoint.
	count := map[deliveryKey]int{}
	for _, d := range state.Deliveries {
		count[deliveryKey{e.names[d.MessageID], obs.EndpointIDs[d.EndpointID]}]++
	}
	want := e.matching()
	for _, k := range sortedKeys(want, count) {
		switch n := count[k]; {
		case want[k] && n != 1:
			add(ruleDuplicates, k.String(), fmt.Sprintf("%d Deliveries, want 1: the Endpoint's filter matches the Message", n))
		case !want[k]:
			add(ruleDuplicates, k.String(), fmt.Sprintf("%d Deliveries, want none: the Endpoint's filter doesn't match the Message", n))
		}
	}

	return sortViolations(e.violations, finalStateRules...)
}

// answeredInTime reports whether an Endpoint answered a with a 2xx within
// the timeout.
func answeredInTime(a endpointtest.Attempt) bool {
	return succeeded(a) && !a.AnsweredAt.IsZero() && a.AnsweredAt.Sub(a.ReceivedAt) <= attemptTimeout
}

// sortedKeys returns the keys of a and b, in order of name.
func sortedKeys[V1, V2 any](a map[deliveryKey]V1, b map[deliveryKey]V2) []deliveryKey {
	var keys []deliveryKey
	for k := range a {
		keys = append(keys, k)
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(x, y deliveryKey) int { return strings.Compare(x.String(), y.String()) })
	return keys
}
