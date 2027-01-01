package main

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

const allClear = "Resolved at"

// firedGroup has investigated one batch of n instances of the same alert.
func firedGroup(t *testing.T, n int) (*failureRig, Alert) {
	t.Helper()
	r := newFailureRig(t)
	r.holmes.err = nil
	r.gh = &fakeGH{}
	fps := make([]string, 0, n-1)
	for i := 1; i < n; i++ {
		fps = append(fps, fmt.Sprintf("fp-%d", i))
	}
	a := joined(named("fp-0", "PodCrash"), fps...)
	r.fire(t, a)
	return r, a
}

func gone(a Alert) Alert {
	a.Status, a.Siblings = statusResolved, nil
	return a
}

func TestAGroupGetsOneAllClearWhenItsLastInstanceResolves(t *testing.T) {
	r, a := firedGroup(t, 10)
	all := instances(a)
	for _, one := range all[:9] {
		r.fire(t, gone(one))
	}
	if n := count(r.discord.texts, allClear); n != 0 {
		t.Fatalf("all-clears = %d while an instance still fires, want none", n)
	}
	r.fire(t, gone(all[9]))
	if n := count(r.discord.texts, allClear); n != 1 {
		t.Fatalf("all-clears = %d, want one for the group", n)
	}
	if n := count(r.jira.comments, "reported this alert resolved"); n != 10 {
		t.Fatalf("resolve comments = %d, want the ticket to record all 10", n)
	}
}

func TestARefireAfterTheAllClearEarnsAnother(t *testing.T) {
	r, a := firedGroup(t, 3)
	for _, one := range instances(a) {
		r.fire(t, gone(one))
	}
	again := a.Siblings[0]
	again.StartsAt = "2026-01-01T05:00:00Z"
	r.clk.advance(time.Hour)
	before := len(r.discord.texts)
	r.fire(t, again)
	if len(r.discord.texts) != before+1 {
		t.Fatalf("notices = %v, want the new firing posted", r.discord.texts[before:])
	}
	r.fire(t, gone(again))
	if n := count(r.discord.texts, allClear); n != 2 {
		t.Fatalf("all-clears = %d, want one per incident", n)
	}
}

func TestASingleInstanceStillGetsItsAllClear(t *testing.T) {
	r, a := firedGroup(t, 1)
	r.fire(t, gone(a))
	r.fire(t, gone(a))
	if n := count(r.discord.texts, allClear); n != 1 {
		t.Fatalf("all-clears = %d, want one", n)
	}
}

func TestAnotherTicketStillFiringDoesNotHoldBackTheAllClear(t *testing.T) {
	r, a := firedGroup(t, 2)
	r.p.remember(named("fp-other", "DiskFull"), "OPS-99", false)
	for _, one := range instances(a) {
		r.fire(t, gone(one))
	}
	if n := count(r.discord.texts, allClear); n != 1 {
		t.Fatalf("all-clears = %d, want one", n)
	}
}

func TestInstancesResolvingTogetherShareOneAllClear(t *testing.T) {
	for range 50 {
		r, a := firedGroup(t, 4)
		all := instances(a)
		for _, one := range all {
			r.p.markResolved(gone(one))
		}
		var wg sync.WaitGroup
		claims := make(chan bool, len(all))
		for range all {
			wg.Add(1)
			go func() {
				defer wg.Done()
				claims <- r.p.claimAllClear("OPS-1")
			}()
		}
		wg.Wait()
		close(claims)
		won := 0
		for c := range claims {
			if c {
				won++
			}
		}
		if won != 1 {
			t.Fatalf("claims = %d, want exactly one", won)
		}
	}
}
