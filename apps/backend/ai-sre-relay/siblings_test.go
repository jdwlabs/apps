package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// analysedRig has already analysed fp-a, so its next notification is a repeat.
func analysedRig(t *testing.T) (*failureRig, Alert) {
	t.Helper()
	r := newFailureRig(t)
	r.holmes.err = nil
	r.gh = &fakeGH{}
	a := named("fp-a", "PodCrash")
	r.fire(t, a)
	r.discord.texts = nil
	return r, a
}

func joined(a Alert, fps ...string) Alert {
	a.Siblings = nil
	for _, fp := range fps {
		a.Siblings = append(a.Siblings, named(fp, "PodCrash"))
	}
	return a
}

func TestRepeatAloneWritesNoSibling(t *testing.T) {
	r, a := analysedRig(t)
	r.fire(t, a)
	r.fire(t, a)
	if count(r.jira.comments, "Also affected") != 0 || len(r.discord.texts) != 0 {
		t.Fatalf("comments = %v, notices = %v", r.jira.comments, r.discord.texts)
	}
}

func TestLateSiblingsAreWrittenToTheTicketOnce(t *testing.T) {
	r, a := analysedRig(t)
	for range 3 {
		r.fire(t, joined(a, "fp-b", "fp-c"))
	}
	if count(r.jira.comments, "fp-b") != 1 || count(r.jira.comments, "fp-c") != 1 ||
		count(r.jira.comments, "Also affected") != 1 {
		t.Fatalf("comments = %v, want one comment naming fp-b and fp-c", r.jira.comments)
	}
	if count(r.jira.comments, "fp-a") != 0 {
		t.Fatalf("comments = %v, want the analysed alert not listed again", r.jira.comments)
	}
	if len(r.discord.texts) != 0 || r.holmes.calls != 1 {
		t.Fatalf("notices = %v, investigations = %d", r.discord.texts, r.holmes.calls)
	}
}

func TestSiblingPresentAtFirstAnalysisIsNotAddedByARepeat(t *testing.T) {
	r := newFailureRig(t)
	r.holmes.err = nil
	a := joined(named("fp-a", "PodCrash"), "fp-b")
	r.fire(t, a)
	r.fire(t, a)
	if count(r.jira.comments, "Also affected") != 0 {
		t.Fatalf("comments = %v", r.jira.comments)
	}
}

// refire resolves the instance and starts it firing again at a new time.
func refire(t *testing.T, r *failureRig, a *Alert, n int) {
	t.Helper()
	gone := *a
	gone.Status, gone.Siblings = statusResolved, nil
	r.fire(t, gone)
	a.StartsAt = fmt.Sprintf("2026-01-01T%02d:00:00Z", n)
}

func TestRefiredSiblingIsNotWrittenAgain(t *testing.T) {
	r, a := analysedRig(t)
	batch := joined(a, "fp-b")
	r.fire(t, batch)
	refire(t, r, &batch.Siblings[0], 1)
	r.fire(t, batch)
	r.fire(t, batch)
	if count(r.jira.comments, "Also affected") != 1 {
		t.Fatalf("comments = %v, want fp-b named once on the ticket", r.jira.comments)
	}
}

func TestFlappingInstanceAddsNoFurtherComments(t *testing.T) {
	for name, first := range map[string]bool{"sibling": false, "first in batch": true} {
		t.Run(name, func(t *testing.T) {
			r, a := analysedRig(t)
			batch := joined(a, "fp-b")
			flapping := &batch.Siblings[0]
			if first {
				batch = joined(named("fp-b", "PodCrash"), "fp-a")
				flapping = &batch
			}
			r.fire(t, batch)
			for n := 1; n <= 5; n++ {
				refire(t, r, flapping, n)
				r.fire(t, batch)
			}
			if count(r.jira.comments, "Also affected") != 1 || count(r.jira.comments, "fp-b") != 1 {
				t.Fatalf("comments naming instances = %d, want one", count(r.jira.comments, "Also affected"))
			}
		})
	}
}

func TestUnnamedInstanceKeepsItsRetryAcrossARefire(t *testing.T) {
	r, a := analysedRig(t)
	batch := joined(a, "fp-b")
	r.jira.noComments = true
	r.fire(t, batch)
	refire(t, r, &batch.Siblings[0], 1)
	r.fire(t, batch)
	if count(r.discord.texts, "fp-b") != 1 {
		t.Fatalf("notices = %v, want fp-b posted once", r.discord.texts)
	}
	r.jira.noComments = false
	r.fire(t, batch)
	r.fire(t, batch)
	if count(r.jira.comments, "fp-b") != 1 {
		t.Fatalf("comments = %v, want fp-b written once", r.jira.comments)
	}
}

func TestRetryLeavesAnUnanalysedInstanceToBeInvestigated(t *testing.T) {
	r, _ := analysedRig(t)
	batch := joined(named("fp-b", "PodCrash"), "fp-a")
	r.jira.down = true
	r.fire(t, batch)
	r.fire(t, batch)
	r.jira.down = false
	r.fire(t, batch)
	if r.holmes.calls != 4 || count(r.jira.comments, "grouping into this open ticket") != 1 {
		t.Fatalf("investigations = %d, comments = %v", r.holmes.calls, r.jira.comments)
	}
}

func TestRepeatTracksARefiredSiblingsNewFiring(t *testing.T) {
	r, a := analysedRig(t)
	batch := joined(a, "fp-b")
	r.fire(t, batch)
	refire(t, r, &batch.Siblings[0], 1)
	r.fire(t, batch)
	r.fire(t, batch.Siblings[0])
	if r.holmes.calls != 1 {
		t.Fatalf("investigations = %d, want the new firing already tracked", r.holmes.calls)
	}
}

func TestSiblingsPastTheListBoundAreWrittenByTheNextRepeat(t *testing.T) {
	r, a := analysedRig(t)
	var fps []string
	for i := range maxListedInstances + 1 {
		fps = append(fps, fmt.Sprintf("fp-%03d", i))
	}
	batch := joined(a, fps...)
	r.fire(t, batch)
	if count(r.jira.comments, "and 1 more") != 1 || count(r.jira.comments, fps[maxListedInstances]) != 0 {
		t.Fatalf("comments = %d, want the last instance left for later", len(r.jira.comments))
	}
	r.fire(t, batch)
	r.fire(t, batch)
	if count(r.jira.comments, "Also affected") != 2 || count(r.jira.comments, fps[maxListedInstances]) != 1 ||
		count(r.jira.comments, fps[0]) != 1 {
		t.Fatalf("comments naming instances = %d", count(r.jira.comments, "Also affected"))
	}
}

func TestUnwritableLateSiblingIsPostedOnceAndWrittenWhenJiraRecovers(t *testing.T) {
	r, a := analysedRig(t)
	r.jira.noComments = true
	batch := joined(a, "fp-b")
	for range 3 {
		r.fire(t, batch)
	}
	if len(r.discord.texts) != 1 || count(r.discord.texts, "fp-b") != 1 ||
		count(r.discord.texts, "could not record") != 1 {
		t.Fatalf("notices = %v, want fp-b posted once", r.discord.texts)
	}

	// An unrelated success must not make the same instance news again.
	r.fire(t, named("fp-x", "Other"))
	r.discord.texts = nil
	r.fire(t, batch)
	if len(r.discord.texts) != 0 {
		t.Fatalf("notices = %v, want no second post", r.discord.texts)
	}

	r.jira.noComments = false
	r.fire(t, batch)
	r.fire(t, batch)
	if count(r.jira.comments, "fp-b") != 1 {
		t.Fatalf("comments = %v, want fp-b written once after Jira recovers", r.jira.comments)
	}
}

func TestLateSiblingPastTheCommentCeilingIsPostedOnce(t *testing.T) {
	r, a := analysedRig(t)
	r.p.jira.(*JiraClient).noisy["OPS-1"] = noisyState{count: maxNoisyCommentsPerTicket}
	for range 3 {
		r.fire(t, joined(a, "fp-b"))
	}
	if len(r.jira.comments) != 0 || len(r.discord.texts) != 1 || count(r.discord.texts, "fp-b") != 1 {
		t.Fatalf("comments = %v, notices = %v", r.jira.comments, r.discord.texts)
	}
}

func TestLateSiblingNoticeDiscordRefusedIsRetried(t *testing.T) {
	r, a := analysedRig(t)
	r.jira.noComments, r.discord.reject = true, true
	r.fire(t, joined(a, "fp-b"))
	r.discord.reject = false
	r.fire(t, joined(a, "fp-b"))
	r.fire(t, joined(a, "fp-b"))
	if count(r.discord.texts, "fp-b") != 1 {
		t.Fatalf("notices = %v, want fp-b posted once", r.discord.texts)
	}
}

func TestUnwritableSiblingsPastTheNoticeBoundAreNamedLater(t *testing.T) {
	r, a := analysedRig(t)
	r.jira.noComments = true
	var fps []string
	for i := range maxNoticeInstances + 1 {
		fps = append(fps, fmt.Sprintf("fp-%02d", i))
	}
	for range 3 {
		r.fire(t, joined(a, fps...))
	}
	if len(r.discord.texts) != 2 || count(r.discord.texts, fps[0]) != 1 ||
		count(r.discord.texts, fps[maxNoticeInstances]) != 1 {
		t.Fatalf("notices = %v, want every instance named once", r.discord.texts)
	}
}

func TestLateSiblingInConcurrentBatchesIsWrittenOnce(t *testing.T) {
	r, a := analysedRig(t)
	other := named("fp-c", "PodCrash")
	other.Labels["namespace"] = "other"
	r.fire(t, other)
	before := count(r.jira.comments, "fp-b")

	var wg sync.WaitGroup
	for i := range 8 {
		rep := a
		if i%2 == 0 {
			rep = other
		}
		wg.Go(func() { r.fire(t, joined(rep, "fp-b")) })
	}
	wg.Wait()
	if got := count(r.jira.comments, "fp-b") - before; got != 1 {
		t.Fatalf("fp-b written %d times: %v", got, r.jira.comments)
	}
}

func TestSiblingIsWrittenOnceWhenTrackingIsFull(t *testing.T) {
	r, a := analysedRig(t)
	for i := len(r.p.active); i < maxTrackedFirings; i++ {
		r.p.active[fmt.Sprintf("filler-%d", i)] = firing{}
	}
	for range 3 {
		r.fire(t, joined(a, "fp-b"))
	}
	if count(r.jira.comments, "fp-b") != 1 {
		t.Fatalf("comments = %v, want fp-b once", r.jira.comments)
	}
}

// Alertmanager orders a batch by labels, so a new instance can arrive first and
// stand for the ones already on the ticket.
func TestNewInstanceThatSortsFirstIsNamedOnce(t *testing.T) {
	r, a := analysedRig(t)
	batch := joined(named("fp-b", "PodCrash"), "fp-a")
	for range 3 {
		r.fire(t, batch)
	}
	if count(r.jira.comments, "fp-b") != 1 || count(r.jira.comments, a.Fingerprint) != 0 {
		t.Fatalf("comments = %v, want fp-b named once", r.jira.comments)
	}
	if r.holmes.calls != 2 {
		t.Fatalf("investigations = %d, want no extra one", r.holmes.calls)
	}
}

func TestNewInstanceListedByAFailedInvestigationIsNotNamedAgain(t *testing.T) {
	r, _ := analysedRig(t)
	batch := joined(named("fp-b", "PodCrash"), "fp-a", "fp-c")
	r.holmes.err = errors.New("Holmes is unavailable")
	r.fire(t, batch)
	r.holmes.err = nil
	r.fire(t, batch)
	r.fire(t, batch)
	if count(r.jira.comments, "fp-b") != 1 || count(r.jira.comments, "fp-c") != 1 {
		t.Fatalf("comments = %v, want each named once", r.jira.comments)
	}
}

func TestNewInstanceIsPostedOnceWhileJiraIsDown(t *testing.T) {
	for name, batch := range map[string]Alert{
		"as sibling":        joined(named("fp-a", "PodCrash"), "fp-b"),
		"as representative": joined(named("fp-b", "PodCrash"), "fp-a"),
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := analysedRig(t)
			r.jira.down = true
			for range 3 {
				r.fire(t, batch)
			}
			if count(r.discord.texts, "fp-b") != 1 || count(r.discord.texts, "fp-a") != 0 {
				t.Fatalf("notices = %v, want fp-b posted once", r.discord.texts)
			}
			r.jira.down = false
			r.fire(t, batch)
			r.fire(t, batch)
			if count(r.jira.comments, "fp-b") != 1 {
				t.Fatalf("comments = %v, want fp-b written once after recovery", r.jira.comments)
			}
		})
	}
}

func TestNewRepresentativeIsStillAnalysedOntoTheTicketAfterJiraRecovers(t *testing.T) {
	r, _ := analysedRig(t)
	batch := joined(named("fp-b", "PodCrash"), "fp-a")
	r.jira.down = true
	r.fire(t, batch)
	r.jira.down = false
	r.fire(t, batch)
	if r.holmes.calls != 3 || count(r.jira.comments, "grouping into this open ticket") != 1 {
		t.Fatalf("investigations = %d, comments = %v", r.holmes.calls, r.jira.comments)
	}
}

func TestUnnamedInstanceIsWrittenWhenItComesFirst(t *testing.T) {
	r, a := analysedRig(t)
	r.jira.noComments = true
	r.fire(t, joined(a, "fp-b"))
	r.jira.noComments = false
	r.fire(t, named("fp-b", "PodCrash"))
	r.fire(t, named("fp-b", "PodCrash"))
	if count(r.jira.comments, "Also affected") != 1 || count(r.jira.comments, "fp-b") != 1 {
		t.Fatalf("comments = %v, want fp-b written once", r.jira.comments)
	}
}

func TestListedInstanceWhoseInvestigationFailsIsReportedOnTheTicket(t *testing.T) {
	r, a := analysedRig(t)
	r.fire(t, joined(a, "fp-b"))
	// Untracked, as past the ceiling, so it is investigated on its own.
	r.p.forget(named("fp-b", "PodCrash"))
	r.holmes.err = errors.New("Holmes is unavailable")
	r.fire(t, named("fp-b", "PodCrash"))
	if count(r.jira.comments, "investigation failed") != 1 {
		t.Fatalf("comments = %v, want the failure on the ticket", r.jira.comments)
	}
}

func TestReopenedTicketDoesNotListItsOwnAlertAsNew(t *testing.T) {
	j := &fakeJira{key: "OPS-1"}
	p := NewPipeline(&countingHolmes{}, fakePatcher{p: nil}, j, &fakeGH{}, &fakeDiscord{}, silentLogger())
	batch := joined(named("fp-a", "PodCrash"), "fp-b")
	_ = p.Handle(context.Background(), batch)
	j.closed = true
	_ = p.Handle(context.Background(), batch)
	if slices.Contains(j.listed, "fp-a") {
		t.Fatalf("listed = %v", j.listed)
	}
}

func TestInstanceTrackedOnAnotherTicketIsNamedOnThisOne(t *testing.T) {
	r, a := analysedRig(t)
	batch := joined(a, "fp-b")
	r.p.active["fp-b"] = firing{startsAt: batch.Siblings[0].StartsAt, issue: "OPS-9"}
	r.fire(t, batch)
	if count(r.jira.comments, "fp-b") != 1 {
		t.Fatalf("comments = %v", r.jira.comments)
	}
}

func TestWrittenInstanceIsNotOfferedAgain(t *testing.T) {
	r, a := analysedRig(t)
	r.jira.noComments = true
	r.fire(t, joined(a, "fp-b"))
	r.jira.noComments = false
	r.fire(t, joined(a, "fp-b"))
	// Without the client's own record, only the pipeline's claim prevents it.
	r.p.jira.(*JiraClient).failureRecords = nil
	r.fire(t, joined(a, "fp-b"))
	if count(r.jira.comments, "fp-b") != 1 {
		t.Fatalf("comments = %v, want fp-b once", r.jira.comments)
	}
}

func TestInstanceCommentsCountTowardsTheCeiling(t *testing.T) {
	r, a := analysedRig(t)
	// Room for the repeat's "still firing" note and one list of instances.
	r.p.jira.(*JiraClient).noisy["OPS-1"] = noisyState{count: maxNoisyCommentsPerTicket - 2}
	r.fire(t, joined(a, "fp-b"))
	r.fire(t, joined(a, "fp-b", "fp-c"))
	if count(r.jira.comments, "fp-b") != 1 || count(r.jira.comments, "fp-c") != 0 || count(r.discord.texts, "fp-c") != 1 {
		t.Fatalf("comments = %v, notices = %v", r.jira.comments, r.discord.texts)
	}
}

func TestUnwritableInstanceCountsAsAFailedWrite(t *testing.T) {
	r, a := analysedRig(t)
	r.jira.noComments = true
	r.fire(t, joined(a, "fp-b"))
	if !strings.Contains(metricsText(r.p), "ai_sre_relay_jira_upsert_failures_total 1\n") {
		t.Fatal(metricsText(r.p))
	}
}

func TestUntrackedInstanceIsNotPosted(t *testing.T) {
	r, a := analysedRig(t)
	for i := len(r.p.active); i < maxTrackedFirings; i++ {
		r.p.active[fmt.Sprintf("filler-%d", i)] = firing{}
	}
	r.jira.noComments = true
	r.fire(t, joined(a, "fp-b"))
	if len(r.discord.texts) != 0 {
		t.Fatalf("notices = %v", r.discord.texts)
	}
}

func TestInstanceWithoutAFingerprintIsNotListed(t *testing.T) {
	r, a := analysedRig(t)
	r.fire(t, joined(a, ""))
	if count(r.jira.comments, "Also affected") != 0 {
		t.Fatalf("comments = %v", r.jira.comments)
	}
}

func TestFailedUpsertNeverMovesAnInstanceToAnotherTicket(t *testing.T) {
	clk := &fakeClock{}
	j := &fakeJira{key: "OPS-2", upsertErr: errors.New("jira down")}
	p := newTestPipeline(t, &countingHolmes{}, j, time.Hour, clk)
	ctx := context.Background()
	batch := joined(named("fp-a", "PodCrash"), "fp-s", "fp-u")
	s := batch.Siblings[0]
	other := named("fp-t", "PodCrash")
	p.active["fp-a"] = firing{startsAt: "2025-12-31T00:00:00Z", issue: "OPS-1"}
	p.active["fp-s"] = firing{startsAt: s.StartsAt, issue: "OPS-2"}
	p.active["fp-t"] = firing{startsAt: other.StartsAt, issue: "OPS-2"}

	_ = p.Handle(ctx, batch)
	if got := p.active["fp-u"].issue; got != "OPS-2" {
		t.Fatalf("fp-u on %s, want the ticket of the current firing", got)
	}
	if got := p.active["fp-a"].issue; got != "OPS-1" {
		t.Fatalf("fp-a moved to %s", got)
	}
	resolve := func(fps ...string) {
		for _, fp := range fps {
			gone := named(fp, "PodCrash")
			gone.Status = statusResolved
			_ = p.Handle(ctx, gone)
		}
		clk.advance(2 * time.Hour)
		p.SweepResolved(ctx)
	}
	// fp-s still fires, so the rest of its ticket clearing must not close it.
	resolve("fp-t", "fp-u")
	if len(j.closes) != 0 || p.active["fp-s"].issue != "OPS-2" {
		t.Fatalf("closes = %d, fp-s on %s", len(j.closes), p.active["fp-s"].issue)
	}
	resolve("fp-a")
	if len(j.closes) != 1 {
		t.Fatalf("closes = %d, want only fp-a's own ticket closed", len(j.closes))
	}
}

func TestClosedTicketAlertIsNamedOnlyOnADifferentTicket(t *testing.T) {
	for name, tc := range map[string]struct {
		landsOn IssueKey
		listed  bool
	}{
		"same ticket reopened": {"OPS-1", false},
		"another ticket":       {"OPS-2", true},
	} {
		t.Run(name, func(t *testing.T) {
			j := &fakeJira{key: "OPS-1"}
			p := NewPipeline(&countingHolmes{}, fakePatcher{p: nil}, j, &fakeGH{}, &fakeDiscord{}, silentLogger())
			batch := joined(named("fp-a", "PodCrash"), "fp-b")
			_ = p.Handle(context.Background(), batch)
			j.key = "OPS-2"
			_ = p.Handle(context.Background(), named("fp-c", "PodCrash"))

			j.closed, j.key = true, tc.landsOn
			_ = p.Handle(context.Background(), named("fp-a", "PodCrash"))
			if got := slices.Contains(j.listed, "fp-a"); got != tc.listed {
				t.Fatalf("listed = %v", j.listed)
			}
		})
	}
}

// Another batch may file an instance on its own ticket at any moment, and an
// analysis that could not be written must not take it back.
func TestUnfiledAnalysisNeverTakesAnInstanceBack(t *testing.T) {
	ctx, log := context.Background(), silentLogger()
	a := joined(named("fp-a", "PodCrash"), "fp-b")
	for range 20000 {
		p := newTestPipeline(t, &countingHolmes{}, &fakeJira{upsertErr: errors.New("jira down")}, time.Hour, &fakeClock{})
		p.remember(a, "OPS-1", false)
		moved := make(chan struct{})
		go func() {
			defer close(moved)
			p.remember(a.Siblings[0], "OPS-2", false)
		}()
		p.recordUnfiled(ctx, log, a, "")
		<-moved
		if got := p.active["fp-b"].issue; got != "OPS-2" {
			t.Fatalf("fp-b on %s, want the ticket that filed it", got)
		}
	}
}
