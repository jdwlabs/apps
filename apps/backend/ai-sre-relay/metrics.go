package main

import (
	"fmt"
	"io"
	"sync/atomic"
)

// counters is the relay's own operational signal. Skipping a repeat is
// indistinguishable from a stalled pipeline unless both outcomes are counted,
// so the ratio between the run and skip counts is the thing worth alerting on.
//
// Written by hand in the Prometheus text exposition format: the relay carries
// no metrics dependency today, and this handful of counters does not justify
// adding one to a 32Mi replica.
type counters struct {
	investigationsRun atomic.Int64
	repeatsSkipped    atomic.Int64
	// investigationsOK and investigationsFailed split investigationsRun by
	// outcome: failures with no successes is a dead investigator.
	investigationsOK     atomic.Int64
	investigationsFailed atomic.Int64
	// jiraUpsertFailures counts alerts whose ticket could not be written.
	jiraUpsertFailures atomic.Int64
	// reposRejected counts remediations produced and then dropped at the
	// allowlist. It is the difference between "no alert ever warranted a PR"
	// and "every PR this arm proposed was aimed somewhere it may not write" —
	// two states that look identical from the outside as a PR count of zero.
	reposRejected atomic.Int64
	// pathsRejected is the same signal one level down: the repository was
	// right and the file was not — unwatched by ArgoCD or nonexistent. Every
	// unusable PR before this gate existed would have counted here.
	pathsRejected atomic.Int64
	// contentRejected counts remediations refused for what they would commit
	// — a Secret manifest or a placeholder credential — wherever they aimed.
	contentRejected atomic.Int64
	// unverifiedRejected counts remediations refused because they could not
	// cite a live read from the investigation showing the defect they fix.
	unverifiedRejected atomic.Int64
	// branchesSkipped counts proposals dropped because the ticket's PR branch
	// already existed. Expected to tick on refires; a burst means a ticket is
	// generating a new proposal every cycle and its PR should be looked at.
	branchesSkipped atomic.Int64
	// branchesOrphaned counts proposals dropped because the ticket's PR
	// branch already existed but carried no pull request in any state — a
	// previous run failed after creating the branch and never opened one.
	// Unlike branchesSkipped this is never expected: any nonzero rate means a
	// commit is sitting unseen and wants a human to go look.
	branchesOrphaned atomic.Int64
	// ticketsAutoClosed counts tickets the relay closed itself after their
	// alert stayed resolved for the grace period. Read against the rate of
	// investigations: a zero here while investigations keep landing means
	// resolve notifications are not arriving (send_resolved off on the
	// receiver, most likely) and every ticket is again waiting on a human.
	ticketsAutoClosed atomic.Int64
	// ticketReopens and ticketReopensFailed count closes that raced a re-fire
	// and had to be undone. A failed reopen is terminal: the ticket is Done
	// while its alert is firing, and no later notification repairs it.
	ticketReopens       atomic.Int64
	ticketReopensFailed atomic.Int64
	// datalossKeptOpen counts data-loss resolves left on an open ticket for a
	// human; datalossGrowth counts repeats re-investigated because the
	// alert's value grew.
	datalossKeptOpen atomic.Int64
	datalossGrowth   atomic.Int64
	// fingerprintsUntracked counts alerts that could not be tracked because
	// the bounded table was full. Each one silently loses both repeat
	// suppression and auto-close, so any nonzero value is a reason to raise
	// the ceiling or look for a fingerprint storm.
	fingerprintsUntracked atomic.Int64
	// alertsRejected counts refusal responses, not distinct alerts: a sender
	// retrying one alert increments it once per attempt, so during a storm it
	// runs an order of magnitude above the number of alerts actually affected.
	// Read it as refusal pressure and alert on its rate, never as a count of
	// lost coverage. It is still the only signal there is — every other counter
	// here is incremented from inside the pipeline, which a refused alert never
	// reaches, so without it an overflow is invisible to Prometheus and only a
	// burst of unread ERROR lines marks the gap.
	alertsRejected atomic.Int64
	// commentsSuppressed counts repeat/regroup ticket comments withheld by the
	// per-ticket bounds. A steady rate is the bound working; it exists so the
	// silence on a ticket is explainable.
	commentsSuppressed atomic.Int64
}

func (c *counters) writeTo(w io.Writer) {
	fmt.Fprint(w, "# HELP ai_sre_relay_investigations_run_total Alert investigations executed.\n")
	fmt.Fprint(w, "# TYPE ai_sre_relay_investigations_run_total counter\n")
	fmt.Fprintf(w, "ai_sre_relay_investigations_run_total %d\n", c.investigationsRun.Load())
	fmt.Fprint(w, "# HELP ai_sre_relay_investigations_total Finished investigations by result.\n")
	fmt.Fprint(w, "# TYPE ai_sre_relay_investigations_total counter\n")
	fmt.Fprintf(w, "ai_sre_relay_investigations_total{result=\"ok\"} %d\n", c.investigationsOK.Load())
	fmt.Fprintf(w, "ai_sre_relay_investigations_total{result=\"failed\"} %d\n", c.investigationsFailed.Load())
	fmt.Fprint(w, "# HELP ai_sre_relay_jira_upsert_failures_total Alerts whose Jira ticket could not be filed or updated.\n")
	fmt.Fprint(w, "# TYPE ai_sre_relay_jira_upsert_failures_total counter\n")
	fmt.Fprintf(w, "ai_sre_relay_jira_upsert_failures_total %d\n", c.jiraUpsertFailures.Load())
	fmt.Fprint(w, "# HELP ai_sre_relay_repeats_skipped_total Repeat notifications not investigated because an open ticket already covers the firing episode.\n")
	fmt.Fprint(w, "# TYPE ai_sre_relay_repeats_skipped_total counter\n")
	fmt.Fprintf(w, "ai_sre_relay_repeats_skipped_total %d\n", c.repeatsSkipped.Load())
	fmt.Fprint(w, "# HELP ai_sre_relay_repo_rejections_total Remediations discarded because the proposed repository was not allowlisted.\n")
	fmt.Fprint(w, "# TYPE ai_sre_relay_repo_rejections_total counter\n")
	fmt.Fprintf(w, "ai_sre_relay_repo_rejections_total %d\n", c.reposRejected.Load())
	fmt.Fprint(w, "# HELP ai_sre_relay_path_rejections_total Remediations discarded because the proposed file was not a watched, existing manifest.\n")
	fmt.Fprint(w, "# TYPE ai_sre_relay_path_rejections_total counter\n")
	fmt.Fprintf(w, "ai_sre_relay_path_rejections_total %d\n", c.pathsRejected.Load())
	fmt.Fprint(w, "# HELP ai_sre_relay_content_rejections_total Remediations discarded because the patch body was a Secret manifest, carried a placeholder credential, or was not YAML.\n")
	fmt.Fprint(w, "# TYPE ai_sre_relay_content_rejections_total counter\n")
	fmt.Fprintf(w, "ai_sre_relay_content_rejections_total %d\n", c.contentRejected.Load())
	fmt.Fprint(w, "# HELP ai_sre_relay_unverified_rejections_total Remediations discarded because they cited no live read from the investigation showing the defect.\n")
	fmt.Fprint(w, "# TYPE ai_sre_relay_unverified_rejections_total counter\n")
	fmt.Fprintf(w, "ai_sre_relay_unverified_rejections_total %d\n", c.unverifiedRejected.Load())
	fmt.Fprint(w, "# HELP ai_sre_relay_branches_skipped_total Remediations dropped because a PR branch for the ticket already existed.\n")
	fmt.Fprint(w, "# TYPE ai_sre_relay_branches_skipped_total counter\n")
	fmt.Fprintf(w, "ai_sre_relay_branches_skipped_total %d\n", c.branchesSkipped.Load())
	fmt.Fprint(w, "# HELP ai_sre_relay_branches_orphaned_total Remediations dropped because the ticket's PR branch existed with no pull request in any state, the remnant of a run that failed after creating it.\n")
	fmt.Fprint(w, "# TYPE ai_sre_relay_branches_orphaned_total counter\n")
	fmt.Fprintf(w, "ai_sre_relay_branches_orphaned_total %d\n", c.branchesOrphaned.Load())
	fmt.Fprint(w, "# HELP ai_sre_relay_tickets_auto_closed_total Tickets the relay transitioned to Done after their alert stayed resolved for the close grace period.\n")
	fmt.Fprint(w, "# TYPE ai_sre_relay_tickets_auto_closed_total counter\n")
	fmt.Fprintf(w, "ai_sre_relay_tickets_auto_closed_total %d\n", c.ticketsAutoClosed.Load())
	fmt.Fprint(w, "# HELP ai_sre_relay_ticket_reopens_total Tickets reopened after an automatic close raced the alert firing again, by outcome.\n")
	fmt.Fprint(w, "# TYPE ai_sre_relay_ticket_reopens_total counter\n")
	fmt.Fprintf(w, "ai_sre_relay_ticket_reopens_total{result=\"ok\"} %d\n", c.ticketReopens.Load())
	fmt.Fprintf(w, "ai_sre_relay_ticket_reopens_total{result=\"failed\"} %d\n", c.ticketReopensFailed.Load())
	fmt.Fprint(w, "# HELP ai_sre_relay_dataloss_kept_open_total Data-loss alert resolves recorded on a ticket that was deliberately left open for human confirmation.\n")
	fmt.Fprint(w, "# TYPE ai_sre_relay_dataloss_kept_open_total counter\n")
	fmt.Fprintf(w, "ai_sre_relay_dataloss_kept_open_total %d\n", c.datalossKeptOpen.Load())
	fmt.Fprint(w, "# HELP ai_sre_relay_dataloss_growth_total Repeat data-loss alerts re-investigated because their value grew materially.\n")
	fmt.Fprint(w, "# TYPE ai_sre_relay_dataloss_growth_total counter\n")
	fmt.Fprintf(w, "ai_sre_relay_dataloss_growth_total %d\n", c.datalossGrowth.Load())
	fmt.Fprint(w, "# HELP ai_sre_relay_fingerprints_untracked_total Alerts left untracked because the fingerprint table was at its ceiling; each loses repeat suppression and auto-close.\n")
	fmt.Fprint(w, "# TYPE ai_sre_relay_fingerprints_untracked_total counter\n")
	fmt.Fprintf(w, "ai_sre_relay_fingerprints_untracked_total %d\n", c.fingerprintsUntracked.Load())
	fmt.Fprint(w, "# HELP ai_sre_relay_alerts_rejected_total Refusal responses returned because the investigation queue was full, including repeated sender retries of the same alert; not a count of distinct alerts.\n")
	fmt.Fprint(w, "# TYPE ai_sre_relay_alerts_rejected_total counter\n")
	fmt.Fprintf(w, "ai_sre_relay_alerts_rejected_total %d\n", c.alertsRejected.Load())
	fmt.Fprint(w, "# HELP ai_sre_relay_comments_suppressed_total Repeat or regroup Jira comments withheld because the ticket already has that text, got one recently, or hit its ceiling.\n")
	fmt.Fprint(w, "# TYPE ai_sre_relay_comments_suppressed_total counter\n")
	fmt.Fprintf(w, "ai_sre_relay_comments_suppressed_total %d\n", c.commentsSuppressed.Load())
}
