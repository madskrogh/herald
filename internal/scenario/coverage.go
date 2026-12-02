package scenario

import (
	"fmt"
	"maps"
	"slices"
)

// CheckCoverage checks that s has every Endpoint behaviour, fault and kind
// of Idempotency-Key the comparison depends on, and that every Endpoint gets
// a Delivery. It also checks that s gives no Endpoint more Deliveries in a
// phase than keeps its timing the same from run to run. It returns each
// rule s breaks. Tests use it: the judge package's, on the committed
// traffic file, and the generator's, on its drafts.
func CheckCoverage(s Scenario) []error {
	var problems []error
	add := func(format string, args ...any) { problems = append(problems, fmt.Errorf(format, args...)) }

	// Every Endpoint behaviour and every fault.
	wantBehaviours := []Behaviour{Succeed, Fail, Slow, TimeOut, Reset, Malformed, Oversized, Redirect, TLSError, Flap}
	wantFaults := []Fault{DispatcherRestarted, NATSPaused, PostgresSlowed}
	// Endpoints whose Deliveries take more than one Attempt, or whose
	// Attempts take seconds. With more Deliveries in a phase than the
	// Attempts an Endpoint may have in flight (R-19), one Delivery's Attempts
	// would wait for another's, and their timing would vary from run to run.
	bounded := map[Behaviour]bool{
		Fail: true, Reset: true, Malformed: true, Flap: true,
		Slow: true, TimeOut: true, Redirect: true, TLSError: true,
	}
	// sameEveryTime are the behaviours that answer every Attempt the same.
	// While Postgres is slowed, a dispatcher may make an Attempt again, and
	// any other behaviour would answer the later Attempts differently.
	sameEveryTime := map[Behaviour]bool{Succeed: true, Oversized: true}

	deliveries := map[string]int{}
	endpoints := map[string]Endpoint{}
	applications := map[string]Application{}
	behaviours := map[Behaviour]bool{}
	for _, app := range s.Applications {
		applications[app.Name] = app
		for _, ep := range app.Endpoints {
			endpoints[ep.Name] = ep
			behaviours[ep.Behaviour] = true
		}
	}
	faults := map[Fault]bool{}
	keys := map[string]Message{}
	var sent []Message
	var repeats, conflicts int
	for i, phase := range s.Phases {
		faults[phase.Fault] = true
		inPhase := map[string]int{}
		for _, m := range phase.Messages {
			if prev, ok := keys[m.IdempotencyKey]; ok && m.IdempotencyKey != "" {
				if prev.Application == m.Application && prev.EventType == m.EventType && prev.Payload == m.Payload {
					repeats++
					continue
				}
				conflicts++
				continue
			}
			keys[m.IdempotencyKey] = m
			sent = append(sent, m)
			app, ok := applications[m.Application]
			if !ok {
				add("Message %s is for Application %q, which the traffic doesn't have", m.Name, m.Application)
				continue
			}
			reached := 0
			for _, ep := range app.Endpoints {
				if matches(ep.Filter, m.EventType) {
					deliveries[ep.Name]++
					inPhase[ep.Name]++
					reached++
				}
			}
			if reached == 0 {
				add("Message %s (%s) reaches no Endpoint", m.Name, m.EventType)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(inPhase)) {
			ep, n := endpoints[name], inPhase[name]
			if bounded[ep.Behaviour] && n > maxInFlight {
				add("Endpoint %s (%s) gets %d Deliveries in phase %d, more than it may have in flight", name, ep.Behaviour, n, i+1)
			}
			if phase.Fault == PostgresSlowed && !sameEveryTime[ep.Behaviour] {
				add("Endpoint %s (%s) gets a Delivery while Postgres is slowed", name, ep.Behaviour)
			}
		}
	}

	for _, b := range wantBehaviours {
		if !behaviours[b] {
			add("no Endpoint behaves as %q", b)
		}
	}
	for _, f := range wantFaults {
		if !faults[f] {
			add("no phase has fault %q", f)
		}
	}
	var small, large int
	for _, m := range sent {
		switch {
		case len(m.Payload) < 1<<10:
			small++
		case len(m.Payload) >= 64<<10:
			large++
		}
	}
	if small == 0 || large == 0 {
		add("%d payloads under 1 KiB and %d of 64 KiB or more, want some of each", small, large)
	}
	if repeats == 0 || conflicts == 0 {
		add("%d repeated and %d conflicting Idempotency-Keys, want some of each", repeats, conflicts)
	}
	for _, name := range slices.Sorted(maps.Keys(endpoints)) {
		ep, n := endpoints[name], deliveries[name]
		switch {
		case n == 0:
			add("Endpoint %s (%s) gets no Delivery", name, ep.Behaviour)
		case ep.Behaviour == TLSError && n != 1:
			add("Endpoint %s gets %d Deliveries; a TLS handshake carries no webhook-id, so it must get one", name, n)
		}
	}
	return problems
}
