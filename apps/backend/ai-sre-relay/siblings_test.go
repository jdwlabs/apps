package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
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

func TestRefiredSiblingIsWrittenAgain(t *testing.T) {
	r, a := analysedRig(t)
	batch := joined(a, "fp-b")
	r.fire(t, batch)

	gone := batch.Siblings[0]
	gone.Status = statusResolved
	r.fire(t, gone)
	batch.Siblings[0].StartsAt = "2026-01-01T01:00:00Z"
	r.fire(t, batch)
	r.fire(t, batch)
	if count(r.jira.comments, "Also affected") != 2 {
		t.Fatalf("comments = %v, want one per firing of fp-b", r.jira.comments)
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
