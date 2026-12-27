package main

import (
	"context"
	"testing"
	"time"
)

// hookHolmes runs during inside one chosen investigation.
type hookHolmes struct {
	on     int
	during func(ctx context.Context)
	n      int
}

func (h *hookHolmes) Investigate(ctx context.Context, _ Alert) (Analysis, error) {
	h.n++
	if h.n == h.on && h.during != nil {
		h.during(ctx)
	}
	return Analysis{RootCause: "x"}, nil
}

func firingAlert() Alert {
	a := repeatAlert()
	a.Status = statusFiring
	return a
}

func secondEpisode() Alert {
	a := firingAlert()
	a.StartsAt = "2026-07-28T05:00:00Z"
	return a
}

// The ticket is Done when the resolve arrives, so only the investigation that is
// about to reopen it can give the resolve something to apply to.
func TestPipelineResolveDuringInvestigationOfAClosedTicketIsApplied(t *testing.T) {
	clk := &fakeClock{}
	j := &fakeJira{key: "JDWLABS-500"}
	h := &hookHolmes{on: 1}
	p := newTestPipeline(t, h, j, 6*time.Hour, clk)
	h.during = func(ctx context.Context) {
		_ = p.Handle(ctx, resolvedAlert())
		if len(j.resolveNotes) != 0 || len(j.closes) != 0 {
			t.Errorf("resolve applied mid-investigation: notes=%v closes=%v", j.resolveNotes, j.closes)
		}
	}

	if err := p.Handle(context.Background(), repeatAlert()); err != nil {
		t.Fatal(err)
	}
	if len(j.resolveNotes) != 1 {
		t.Fatalf("resolve notes = %v, want one once the investigation ended", j.resolveNotes)
	}
	clk.advance(6 * time.Hour)
	p.SweepResolved(context.Background())
	if len(j.closes) != 1 {
		t.Fatalf("closes = %v, want the ticket closed", j.closes)
	}
}

func TestPipelineSiblingResolveDuringInvestigationIsApplied(t *testing.T) {
	clk := &fakeClock{}
	j := &fakeJira{key: "JDWLABS-501"}
	h := &hookHolmes{on: 1}
	p := newTestPipeline(t, h, j, 6*time.Hour, clk)
	sibling := repeatAlert()
	sibling.Fingerprint = "fp2"
	a := repeatAlert()
	a.Siblings = []Alert{sibling}
	h.during = func(ctx context.Context) {
		r := resolvedAlert()
		r.Fingerprint = "fp2"
		_ = p.Handle(ctx, r)
	}

	if err := p.Handle(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if len(j.resolveNotes) != 1 {
		t.Fatalf("resolve notes = %v, want the sibling's resolve recorded", j.resolveNotes)
	}
}

// The dispatcher coalesces a firing that arrives while the same alert is still
// being investigated, so it has to tell the pipeline the alert is back.
func TestDispatcherRefireDuringInvestigationCancelsTheHeldResolve(t *testing.T) {
	clk := &fakeClock{}
	j := &fakeJira{key: "JDWLABS-502"}
	h := &hookHolmes{on: 2}
	p := newTestPipeline(t, h, j, 6*time.Hour, clk)
	if err := p.Handle(context.Background(), repeatAlert()); err != nil {
		t.Fatal(err)
	}
	d := newDispatcher(p, 0, 4, time.Minute, p.Counters(), silentLogger())
	h.during = func(ctx context.Context) {
		r := resolvedAlert()
		r.StartsAt = secondEpisode().StartsAt
		_ = p.Handle(ctx, r)
		again := secondEpisode()
		again.StartsAt = "2026-07-28T06:00:00Z"
		d.enqueue(again)
	}

	d.enqueue(secondEpisode())
	d.process(<-d.queue)

	clk.advance(24 * time.Hour)
	p.SweepResolved(context.Background())
	if len(j.closes) != 0 {
		t.Fatalf("closed a ticket whose alert fired again: %v", j.closes)
	}
}

func TestDispatcherRefireDropsAResolveStillQueued(t *testing.T) {
	var seen []string
	d := newDispatcher(handlerFunc(func(_ context.Context, a Alert) error {
		seen = append(seen, a.Status)
		return nil
	}), 0, 4, time.Minute, &counters{}, silentLogger())

	d.enqueue(firingAlert())
	d.enqueue(resolvedAlert())
	d.enqueue(firingAlert())
	d.process(<-d.queue)
	// The firing has been handled; this one is queued behind the stale resolve.
	d.process(<-d.queue)

	if len(seen) != 1 || seen[0] != statusFiring {
		t.Fatalf("handled %v, want only the firing", seen)
	}
}
