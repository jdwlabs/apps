package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// failureTicketTimeout and failureNoticeTimeout run on a context detached
	// from the per-alert deadline, which the investigation has often used up.
	failureTicketTimeout = 60 * time.Second
	failureNoticeTimeout = 30 * time.Second

	// outageNoticeInterval is the minimum gap between two notices about the
	// investigator itself.
	outageNoticeInterval = noisyCommentInterval
	// outageRestartGap is the shorter gap before a failure that follows a
	// recovery is announced, so "working again" does not stay the last word.
	outageRestartGap = 30 * time.Minute

	// maxFactRunes keeps a long annotation inside Jira's description limit.
	maxFactRunes = 2000
)

// investigatorNoticeName titles the notices that concern the investigator
// rather than any one alert.
const investigatorNoticeName = "AI-SRE investigations"

// neverConnected reports a request that reached no one: a name that did not
// resolve or a connection that was not made.
func neverConnected(err error) bool {
	var dnsErr *net.DNSError
	var opErr *net.OpError
	return errors.As(err, &dnsErr) || errors.As(err, &opErr) && (opErr.Op == "dial" || opErr.Op == "proxyconnect")
}

// failureReason names why an investigation failed. It is a fixed vocabulary on
// purpose: the error text carries internal URLs and whatever an upstream chose
// to put in them, and this string is published to Jira and Discord.
func failureReason(err error) string {
	var status holmesStatusError
	var netErr net.Error
	var urlErr *url.Error
	var opErr *net.OpError
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "the investigator timed out"
	case errors.Is(err, context.Canceled):
		return "the investigation was cancelled"
	case errors.As(err, &status):
		return fmt.Sprintf("the investigator returned HTTP status %d", int(status))
	case errors.Is(err, errAnalysisEmpty), errors.Is(err, errAnalysisToolCall):
		return "the investigator returned no usable answer"
	case errors.Is(err, errHolmesResponse):
		return "the investigator's response could not be read"
	case neverConnected(err):
		return "the investigator could not be reached (connection error)"
	case errors.As(err, &urlErr), errors.As(err, &opErr):
		return "the connection to the investigator failed"
	default:
		// The transport errors above cover a dead service; anything else is
		// only safe to describe by pointing at the log.
		return "the investigator could not be reached or failed (see the relay log)"
	}
}

// postFailReason is the short class a person reads on a failed investigation.
func postFailReason(err error) string {
	var status holmesStatusError
	var netErr net.Error
	var urlErr *url.Error
	var opErr *net.OpError
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "timed out"
	case errors.Is(err, context.Canceled):
		return "it was cancelled"
	case errors.As(err, &status) && status >= 400 && status < 500:
		return "refused"
	case errors.As(err, &status):
		return "the investigator returned an error"
	case errors.Is(err, errAnalysisEmpty), errors.Is(err, errAnalysisToolCall):
		return "no answer"
	case errors.Is(err, errHolmesResponse):
		return "its answer could not be read"
	case neverConnected(err):
		return "could not be reached"
	case errors.As(err, &urlErr), errors.As(err, &opErr):
		return "the connection failed"
	default:
		return "an unexpected error"
	}
}

// failureReport stands in for an analysis: the alert's own facts and why there
// is nothing more.
func failureReport(a Alert, reason string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "⚠️ Automated investigation failed: %s. This attempt produced no analysis; it is made again the next time Alertmanager notifies this alert.\n", reason)
	for _, f := range [][2]string{
		{"Alert", a.Name()},
		{"Severity", a.Severity()},
		{"Namespace", a.Namespace()},
		{"Pod", a.Labels["pod"]},
		{"Instance", a.Labels["instance"]},
		{"Job", a.Labels["job"]},
		{"Started", a.StartsAt},
		{"Fingerprint", a.Fingerprint},
		{"Summary", a.Annotations["summary"]},
		{"Description", a.Annotations["description"]},
	} {
		// Annotations too: alert rules quote label values in them.
		if v := oneLine(f[1]); v != "" {
			fmt.Fprintf(&b, "\n%s: %s", f[0], truncate(v, maxFactRunes))
		}
	}
	if note := actionNote(a); note != "" {
		b.WriteString("\n\n" + note)
	}
	return b.String()
}

// handleFailure files or updates the alert's ticket without an analysis and
// tells Discord as much as is new. Nothing from here reaches the patch or PR
// steps: there is no finding to remediate.
func (p *Pipeline) handleFailure(ctx context.Context, a Alert, growth string, cause error) {
	log := p.log.With("fingerprint", a.Fingerprint, "alert", a.Name())
	reason := failureReason(cause)
	report := failureReport(a, reason)
	if growth != "" {
		report = growth + "\n\n" + report
	}

	jctx, jcancel := context.WithTimeout(context.WithoutCancel(ctx), failureTicketTimeout)
	defer jcancel()
	issue, err := p.jira.Upsert(jctx, a, Analysis{RootCause: report, Failed: true, Noteworthy: growth != ""})
	missing := instances(a)
	var failed IssueKey
	if err != nil {
		p.counters.jiraUpsertFailures.Add(1)
		log.Error("jira upsert failed for a failed investigation", "err", err)
		failed, issue = issue, ""
	} else {
		// A baseline moves only when the new value was written on the ticket.
		p.remember(a, issue, growth == "")
		p.trackSiblings(a, issue, true)
		p.markFailed(a)
		missing = p.jira.Unrecorded(issue, a)
		if len(missing) == 0 {
			for _, one := range instances(a) {
				p.outage.untold(unfiledSubject(one))
			}
		}
	}

	p.announceFailure(ctx, log, a, cmp.Or(issue, failed), missing, reason, postFailReason(cause), growth)
}

// markFailed makes the next firing investigate again instead of being skipped
// as a repeat, while the ticket stays tracked for its resolve.
func (p *Pipeline) markFailed(a Alert) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, one := range instances(a) {
		if f, ok := p.active[one.Fingerprint]; ok {
			f.failed = true
			p.active[one.Fingerprint] = f
		}
	}
}

// outage collapses investigation failures into a few notices. Failures of
// different alerts share it because their cause is the investigator.
type outage struct {
	mu      sync.Mutex
	failing bool
	// announced is set once the current failing period has been reported, which
	// is what entitles its end to be reported too.
	announced  bool
	since      time.Time
	lastNotice time.Time
	failures   int
	// told holds the tickets (or, with no ticket, the alerts) already posted
	// during this outage.
	told map[string]bool
}

type failureNotices struct {
	start, summary, alert bool
	failures              int
	since                 time.Time
	// The state to restore if Discord does not accept the start or summary.
	wasAnnounced bool
	prevNotice   time.Time
}

// failed records one failure and says which notices it warrants. A new ticket
// is always warranted: the direct Alertmanager route carries only critical
// alerts, so for the rest this is how a person learns of it.
func (o *outage) failed(now time.Time, subjects ...string) failureNotices {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.failing {
		o.failing, o.since, o.failures = true, now, 0
	}
	o.failures++
	n := failureNotices{failures: o.failures, since: o.since, wasAnnounced: o.announced, prevNotice: o.lastNotice}
	quiet := now.Sub(o.lastNotice)
	n.start = !o.announced && (o.lastNotice.IsZero() || quiet >= outageRestartGap)
	n.summary = o.announced && quiet >= outageNoticeInterval
	if n.start || n.summary {
		o.announced, o.lastNotice = true, now
	}
	if n.start || o.told == nil {
		o.told = map[string]bool{}
	}
	for _, subject := range subjects {
		if !o.told[subject] && len(o.told) < maxTrackedFirings {
			o.told[subject] = true
			n.alert = !n.start
		}
	}
	return n
}

// unposted returns the alerts that no notice of this outage has named.
func (o *outage) unposted(alerts []Alert) []Alert {
	o.mu.Lock()
	defer o.mu.Unlock()
	var fresh []Alert
	for _, a := range alerts {
		if !o.told[unfiledSubject(a)] {
			fresh = append(fresh, a)
		}
	}
	return fresh
}

// unsent puts back a start or summary Discord did not accept, so a later
// failure posts it. A start already delivered still earns its recovery.
func (o *outage) unsent(n failureNotices) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.announced, o.lastNotice = n.wasAnnounced, n.prevNotice
}

// untold lets a later failure post the subject again.
func (o *outage) untold(subject string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.told, subject)
}

const unfiledPrefix = "unfiled "

// unfiledSubject stands for an alert instance that no ticket records.
func unfiledSubject(a Alert) string { return unfiledPrefix + a.Fingerprint }

// maxNoticeInstances keeps a notice readable when a wide batch goes unrecorded.
const maxNoticeInstances = 10

// analysed forgets that a ticket was posted as failed, once it has an analysis.
func (o *outage) analysed(issue IssueKey) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.told, string(issue))
}

// succeeded ends a failing period, reporting whether its end is worth a notice.
func (o *outage) succeeded() (bool, int, time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	announce := o.failing && o.announced
	o.failing, o.announced = false, false
	// A later episode of an alert that no ticket records is news again.
	for subject := range o.told {
		if strings.HasPrefix(subject, unfiledPrefix) {
			delete(o.told, subject)
		}
	}
	return announce, o.failures, o.since
}

func investigatorAlert(status string) Alert {
	return Alert{Status: status, Labels: map[string]string{"alertname": investigatorNoticeName, "severity": "warning"}}
}

func (p *Pipeline) announceFailure(ctx context.Context, log *slog.Logger, a Alert, issue IssueKey, missing []Alert, reason, shortReason, growth string) {
	subjects := []string{string(issue)}
	where := fmt.Sprintf("%s records the alert.", issue)
	if len(missing) > 0 {
		// Only the instances the notice names count as posted; the rest are
		// named by a later notification.
		if fresh := p.outage.unposted(missing); len(fresh) > 0 {
			missing = fresh
		}
		subjects = subjects[:0]
		for _, one := range missing[:min(len(missing), maxNoticeInstances)] {
			subjects = append(subjects, unfiledSubject(one))
		}
		if issue == "" {
			where = "No Jira ticket could be filed or updated, so this message may be the only record until the alert notifies again."
		} else {
			where = fmt.Sprintf("%s could not record this alert, so this message is the only record.", issue)
		}
		where += "\n\nAffected instances:\n" + instanceList(missing, maxNoticeInstances, discordText)
	}
	n := p.outage.failed(p.now(), subjects...)
	untold := func() {
		for _, subject := range subjects {
			p.outage.untold(subject)
		}
	}

	nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), failureNoticeTimeout)
	defer cancel()
	send := func(to Alert, text string, key IssueKey, post *Post) bool {
		if err := p.discord.Notify(nctx, to, Analysis{RootCause: text, Post: post}, key, nil, nil); err != nil {
			log.Error("discord failure notice failed", "err", err)
			return false
		}
		return true
	}
	if n.start {
		if !send(investigatorAlert(statusFiring), fmt.Sprintf(
			"⚠️ Investigations started failing: %s. Affected: %s. %s\n\nAlerts keep getting tickets; further failures are summarised at most every %s.",
			reason, discordText(a.Name()), where, outageNoticeInterval), issue, nil) {
			p.outage.unsent(n)
			untold()
		}
		return
	}
	if n.summary {
		if !send(investigatorAlert(statusFiring), fmt.Sprintf(
			"⚠️ Investigations are still failing: %s. %d failed since %s.", reason, n.failures, stamp(n.since)), "", nil) {
			p.outage.unsent(n)
		}
	}
	// An alert its ticket does not record keeps the longer text, which is then
	// the only record of it.
	var post *Post
	if len(missing) == 0 {
		post = &Post{Growth: growth, Ended: p.endedMeanwhile(a), Lost: p.dataloss.isDataLoss(a), Failed: true, FailReason: shortReason}
	}
	if n.alert && !send(a, fmt.Sprintf("⚠️ Investigation failed: %s. %s", reason, where), issue, post) {
		untold()
	}
}

// announceRecovery reports the first successful investigation after announced
// failures.
func (p *Pipeline) announceRecovery(ctx context.Context) {
	announce, failures, since := p.outage.succeeded()
	if !announce {
		return
	}
	nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), failureNoticeTimeout)
	defer cancel()
	text := fmt.Sprintf("✅ Investigations are working again. %d failed since %s. Those tickets get an analysis when their alert next notifies; one that resolved meanwhile keeps only the alert's facts.",
		failures, stamp(since))
	if err := p.discord.Notify(nctx, investigatorAlert(statusResolved), Analysis{RootCause: text}, "", nil, nil); err != nil {
		p.log.Error("discord recovery notice failed", "err", err)
	}
}
