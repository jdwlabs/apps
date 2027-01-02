# ai-sre-relay

Receives Alertmanager webhooks, drives a Holmes investigation, and fans the
result out to Discord, Jira and (behind an allowlist) a remediation pull
request. Design decisions that needed argument live in `docs/adr/` at the repo
root; this file is the operator-facing description of what the relay does with
a ticket over the life of an alert.

---

## Ticket lifecycle

The relay owns one Jira ticket per alert fingerprint and now owns its close as
well as its open. States below are per fingerprint, tracked in process memory.

| Event                                          | What the relay does                                                                            |
| ---------------------------------------------- | ---------------------------------------------------------------------------------------------- |
| `firing`, fingerprint unknown                  | Investigates, upserts a ticket, remembers `fingerprint → issue`                                |
| `firing`, investigation fails                  | Upserts the ticket with the alert's facts and the reason; no patch, no PR                      |
| `firing` after a failed investigation          | Investigates again; the same alert adds nothing new to its ticket                              |
| Investigation succeeds after failing           | Comments the analysis on the same ticket                                                       |
| `firing`, same firing episode, ticket open     | Skips the investigation, comments `Still firing — repeat notification N`, names new instances  |
| `firing`, same firing episode, ticket Done     | Forgets the mapping and investigates afresh; the upsert reopens the Done ticket                |
| `firing` while a close is pending              | Cancels the pending close before investigating                                                 |
| `resolved`, fingerprint known                  | Comments the resolve time, posts a Discord notice, starts the grace window                     |
| `resolved`, fingerprint untracked              | Recovers the ticket by its `amfp-<fingerprint>` label and adopts it, then as above             |
| `resolved`, no open ticket for the fingerprint | No-op — a resolve never opens a ticket                                                         |
| `resolved` while that alert is investigated    | Held, then applied when the investigation ends; dropped if the alert has fired again since     |
| Relay start                                    | Schedules again the closes whose resolve note is still the ticket's last word                  |
| Grace window elapsed, ticket still open        | Transitions the ticket to Done, then comments the resolve time; `tickets_auto_closed_total` +1 |
| Transition landed, closing comment did not     | Counted as closed and logged at Error; never retried, since the ticket is already Done         |
| Grace window elapsed, ticket closed by a human | Drops the pending close, comments nothing                                                      |
| `firing` after the relay closed the ticket     | Investigates and reopens the same ticket rather than filing a duplicate                        |
| `firing` that lost the race with a close       | The close is undone: the ticket is reopened with the reason on it                              |

Two properties are worth stating explicitly, because losing either one is what
made tickets accumulate before:

- **Repeat suppression keys on the fingerprint _and_ the ticket status.** A Done
  ticket never absorbs a firing alert as a repeat, however it was closed — by a
  human, or by the relay itself.
- **A close is always cancellable.** The relay schedules no timers. It records
  a resolve time and re-evaluates "has this stayed resolved long enough" on each
  resolve notification and on a periodic sweep, so a re-fire at any point before
  the window elapses simply erases the resolve time. The resolve time is
  re-read immediately before the close goes out, and a re-fire that still beats
  it — landing while the transition itself is in flight — is repaired by
  reopening the ticket rather than left as a Done ticket for a firing alert.

### When the investigation fails

A connection error, timeout, HTTP error or unusable answer still files or
updates the ticket, under the same labels, dedup, data-loss and close rules.
The reason comes from a fixed list; the raw error stays in the log. The ticket
work has its own 60s budget, since the investigation may have used the whole
per-alert deadline. A failed investigation of an alert instance is written to
its ticket once, including one collapsed into another of the same batch and one
that joins a ticket that already has an analysis. Its list of affected instances
may repeat ones the ticket already names. A new firing of a resolved alert is a
new instance. A grown data-loss value or a reopen is always written.

Discord gets one notice when investigations start failing, then at most one
summary with a count per 6h, and one when they succeed again. Each further
ticket is also posted once, because only critical alerts reach a person by
another route. After a recovery, a new start notice is posted once 30 minutes
have passed since the last start or summary; earlier failures are only
counted. Summaries and recovery are
sent by the next investigation, not by a timer.

An instance that no ticket records, because Jira failed or the ticket is at its
comment ceiling, is named in a Discord post once. A failed write is counted by
`ai_sre_relay_jira_upsert_failures_total`, and the next notification retries it.
An alert that resolves before then never gets written.

### What Discord shows

A post about one alert is for a person who is not in the details, at most 600
characters: a colored dot and level word with what is wrong, `Where:` for a
program or `Affected:` for people, `Probable cause (AI):` (or `Cause not found`),
a line saying so when the investigator doubts it, `Could not find out` when
there is something, one next step, and the ticket. What is wrong is the rule's
own `summary` when the rule has an `action`, so that both messages about an alert
open alike; otherwise it is the investigator's. The all-clear is one line.

The investigator is asked for those parts in a `<summary>` block and for the
full report after it (`ask.txt`). A field over its limit is shortened at a word.
The ticket gets the short answer, then the investigator's suggestion under a
heading that says it is unchecked, then the report; what the model wrote before
the block follows at the end unless it is only filler. Tool results and
tool-call markup are removed.

**The next step in a post is never the model's.** It is the alert rule's
`action`, with the web addresses that `runbook_url` would accept; others read
`(link)`. An action over 220 characters is written whole on the ticket and the
post points there. Where the ticket does not hold it, the post points at the
runbook, and without one it says not to act yet and to ask an agent for the
step; no part of it is quoted. Without an action it asks to
check for planned work when the alert is about something switched off, and
otherwise leaves it to the agents. A data-loss alert keeps the action and
always says to check the data, also once it stops alerting; an opened pull
request is named with its link after the action. When the ticket could not be
written and there is no action and no pull request, the post asks a person to
have an agent look. The other fields are the model's, read after the same cleaning the
post uses, and one that holds a command or tells the reader to change something
is left out (`guard.go`). For a refused cause the post points at the ticket, or
says that the text could not be checked. The filter refuses when in doubt; it
is a second line of defence, not a proof.

Without a short answer the post takes the alert's `summary` and says whether
the report is on the ticket, the investigation failed, or there was no usable
answer, and adds `runbook_url`. The all-clear says `resolved_summary`, else
`Over:` and the summary or name. Links and addresses are removed from the
model's and the alert's text, the runbook address and the safe addresses in
`action` apart, and no post can
mention anyone. Notices about the investigator itself, and the ones naming
instances that no ticket records, keep their longer form.

When Jira cannot be written, the post says so, without sending the reader to a
log, and the full report goes to the relay's log, in the `report` field of
`report not saved to Jira`. A ticket that is known but did not take the report is
linked, and the post says the report could not be saved to it; the same is said
when the ticket has reached its comment limit. Otherwise the post says that the
ticket could not be written, not that there is none. A proposed patch that does not become
a pull request has its rationale and confidence written on the ticket, or in
the log when there is none. A ticket that already has a pull request names it,
once, instead.

### When an instance joins a tracked ticket

An instance that starts firing for a ticket the relay already tracks is named
on it once per ticket, however often it resolves and fires again, whether it
stands for its batch or was collapsed into another, without an extra
investigation. A comment lists at most 100 and leaves the rest to later
notifications. If the ticket cannot be written, or is at its comment ceiling,
Discord names it once (10 per post) and each later notification retries the
ticket. While an analysis cannot be written, an instance already tracked on
another ticket stays on it and is not named. The first analysis the relay
tracks on a ticket lists no instances. An automatic close drops the closed
alert's state, so it may be named again if the ticket is reopened.

Past the tracking ceiling an instance has no state: if Jira refuses it, it is
neither written nor posted, only logged, and a written one may be listed again
once the client evicts its record.

After a restart nothing is tracked, so the next notification is investigated
again and that analysis lists no instances, including one that had not been
written yet.

### Why the close is deferred at all

An alert that goes quiet has not necessarily been fixed — a failing job that
stops being scheduled, a scrape gap, a flapping probe all resolve. The grace
window is the interval in which a condition that was only sleeping wakes up and
cancels its own close. Six hours covers the observed re-fire intervals of the
alerts that mattered (job-freshness rules re-evaluate hourly) without leaving
fixed conditions sitting in an open ticket for days.

### Restart behaviour

Fingerprint state is in-process only, by choice: the relay is a 32Mi replica
with no datastore. The ticket outlives the process, though, and everything that
matters is recovered from it — a firing alert finds its ticket through the
`amfp-` label search in the upsert, a resolve for a fingerprint this process
never saw does the same lookup before giving up, and a close that was pending is
read back at start-up.

A restart also forgets the failure notices' state, so a still-failing
investigator is announced again and each failing alert instance may get one
more comment. Investigations queued or running past the 25s shutdown drain are lost
without a ticket until Alertmanager next notifies.

At start-up the relay reads its open tickets (label `ai-sre`, most recently
updated first, at most 200, one every 500ms) and schedules a close for each one
whose last comment is its own resolve note. The relay shares a Jira account with
a person, so the note is recognised by its exact, unformatted text, not by its
author.

No restored close goes out until a full `RESOLVED_CLOSE_GRACE` after start-up,
however long ago the alert resolved: the ticket does not say whether another
instance on it is still firing, and Alertmanager repeats a firing alert every 4
hours, so one that is shows itself first. A restart within that period starts the
wait again. The closes are then 2 minutes apart, and go out on the next sweeps.

A ticket stays open if anything followed the note: any comment, or any status
change. Both are read again just before the close. Data-loss tickets and
tickets labelled `needs-human` are never restored. Neither are the two NVMe
drive alerts, which Alertmanager repeats only every 120 hours: silence for a
grace period does not show that no other drive is still failing, so after a
restart a person closes those tickets. No restored close goes out
while the same alert name is being investigated. If Jira cannot be read, the
scan is retried every `RESOLVED_SWEEP_INTERVAL`; alert handling does not wait
for it.

The wait relies on a still-firing instance reaching the ticket: one whose
notifications or Jira writes fail for the whole period can still have its ticket
closed by another instance's resolve note. Its next successful notification
reopens the ticket, or files a new one for an instance the ticket is not
labelled with.

A resolve held for a running investigation is lost if the relay stops before
that investigation ends, and that ticket then waits for a human.

One rough edge sits here: a resolve's Jira work runs on a 60s budget of its
own, detached from the per-alert deadline, while shutdown drains for 25s. A
rolling update landing in that gap can cut a close between its transition and
its comment — a Done ticket with no explanation on it. The next sweep will not
retry it, because the ticket is already Done.

---

## Configuration

Environment variables; every one below has a working default.

| Variable                        | Default                                         | Meaning                                                                                                                                                                                                                                                                                                                                                                         |
| ------------------------------- | ----------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `RESOLVED_CLOSE_GRACE`          | `6h`                                            | How long an alert must stay resolved before its ticket is closed                                                                                                                                                                                                                                                                                                                |
| `DATALOSS_ALERTS`               | Minecraft world/chunk/corruption/archive alerts | Comma-separated alertname suffixes treated as data loss: tickets are raised to High, labelled `dataloss` and `needs-human`, never auto-closed, and a growing value is re-investigated. If Jira rejects the priority field the labels are still applied, and a failed priority read is retried on the next upsert. A `dataloss="true"` label or annotation also opts an alert in |
| `DATALOSS_VALUE_ANNOTATION`     | `summary`                                       | Fallback annotation whose first number is the alert's value; a parseable `value` annotation is always preferred, for rules whose summary has no count                                                                                                                                                                                                                           |
| `DATALOSS_GROWTH_PERCENT`       | `10`                                            | Growth over the last investigated value that counts as material                                                                                                                                                                                                                                                                                                                 |
| `RESOLVED_SWEEP_INTERVAL`       | `10m`                                           | How often pending closes are re-evaluated, independent of incoming webhooks                                                                                                                                                                                                                                                                                                     |
| `JIRA_DONE_STATUS`              | `Done`                                          | Status name an automatic close aims for before falling back to the category                                                                                                                                                                                                                                                                                                     |
| `TENANT_REPO`                   | `jdwlabs/platform`                              | Repository whose `tenants/<name>/tenant.yaml` files name each tenant, its namespaces and its `brandColor`                                                                                                                                                                                                                                                                       |
| `INVESTIGATION_TIMEOUT_SECONDS` | `240`                                           | Per-alert deadline for the whole pipeline                                                                                                                                                                                                                                                                                                                                       |
| `MAX_CONCURRENT`                | `4`                                             | Investigation workers                                                                                                                                                                                                                                                                                                                                                           |
| `QUEUE_SIZE`                    | `2×MAX_CONCURRENT`                              | Accepted-but-not-started depth; overflow answers 503                                                                                                                                                                                                                                                                                                                            |

Within one webhook, firing alerts sharing an `alertname` and `namespace` are
investigated once (the first), so a large group takes one queue slot; the
others are tracked against the same ticket, which closes only after all of
them resolve. A skipped repeat does not refresh a sibling's recorded data-loss
value, so growth in a sibling is still re-investigated when it fires. "Still
firing" notes are limited to one per ticket per 6h, an analysis identical to
the last one posted is skipped, and a ticket takes at most 200 such comments
(`ai_sre_relay_comments_suppressed_total` counts the rest). A changed analysis
is always posted.

`JIRA_DONE_STATUS` exists because "Won't Do" and "Duplicate" usually sit in
the Done category too, and closing an incident as a duplicate says something
the relay does not mean. The named status wins; the category is the fallback
for workflows that call it something else.

Both duration variables take Go duration syntax (`6h`, `90m`). An unparseable
or non-positive value is ignored with a warning and the default is used, so a
typo cannot silently turn auto-close into never-close.

### Tenant colors

An alert belongs to the tenant in its `tenant` label, or else to the tenant
that declares its namespace. Its Discord message gets a second, one-line embed
in the tenant's color, and a new ticket gets a `tenant-<name>` label and a
first line in that color. The alert embed keeps its own color, which says how
severe the alert is or that it resolved.

Colors come from `TENANT_REPO` and are re-read hourly, so a change to a
`brandColor` needs no relay release. If GitHub cannot be read, the last known
ones are used and the relay tries again after 10 minutes. A `tenant.yaml` that
is itself unreadable or invalid leaves that tenant unmarked. Loading happens in the
background, so GitHub never delays a notice or a ticket. An alert with no known
tenant is posted unmarked, as is one that arrives before the first load ends.

### Alertmanager receiver requirement

**The relay's webhook receiver must set `send_resolved: true`.** Nothing else
tells the relay a condition cleared: with it off, every ticket the relay opens
stays open until a human closes it, and the auto-close path is dead code. The
`ai-sre` receiver lives in the platform repo at
`tenants/platform/services/kube-prometheus-stack/postInstall/alertmanager-config-externalsecret.yaml`.
Until that flag is on, everything below this line is inert.

---

## Remediation guards

A remediation PR is a model's proposal built from alert text and an
investigation, so the relay treats its path, its body and its claim as
untrusted and checks each in code at the commit path (`OpenPR`), before any
branch, commit or API call. The prompt states the same rules, but only to save
wasted attempts; a model told not to do something has done it anyway.

| Guard                   | Refuses                                                                                                                                                                                                                                                                                                                                                                                                                    | Error               |
| ----------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------- |
| One file                | A reply with more than one proposal, or a field the contract lacks (`files`, extra paths); a file path containing a comma, semicolon or whitespace. One ticket gets one branch, and a branch that already exists is never written again                                                                                                                                                                                    | none (dropped)      |
| Watched layout          | A path outside `GITHUB_PATH_ALLOWLIST`, or on `GITHUB_PATH_DENYLIST`                                                                                                                                                                                                                                                                                                                                                       | `ErrPathNotAllowed` |
| Reconciled by ArgoCD    | A file whose release is not listed in `tenants/<tenant>/tenant.yaml` on `main`, a `values.yaml` of a `rawManifests` release, or a `postInstall/` file of a release without `postInstall: true` — the same rules the services ApplicationSet and the platform repo's orphaned-manifest check apply. An unreadable tenant.yaml refuses                                                                                       | `ErrPathNotAllowed` |
| Existing file           | A file that does not already exist on `main`; the arm edits, it never creates                                                                                                                                                                                                                                                                                                                                              | `ErrPathNotAllowed` |
| No secret material      | Any `kind: Secret` object — top level, later document, `List` item, a values file's extra objects, YAML or JSON embedded in a string, behind an anchor — and any credential-named key holding a placeholder (`change-me`, `<your-token>`, `REPLACE_ME`, …). A `kind: Secret` _reference_ (kind and name only, as in a Gateway `certificateRef`) and template references such as `{{ .key }}` are allowed. Non-YAML refuses | `ErrContentRefused` |
| Live-state verification | A proposal that does not cite one of the investigation's own live reads (Holmes tool calls that succeeded) by id, with an excerpt of at least 12 characters that appears in that read's output, whitespace aside. A read of Secret objects cannot be cited                                                                                                                                                                 | `ErrUnverified`     |

The cited read and the quoted output go into the PR body under **Live-state
verification**. The check proves the excerpt is real cluster output from this
investigation; it does not prove the model drew the right conclusion from it.
That judgement is the reviewer's, and the quote is there so it is made against
the cluster rather than against the model's prose.

A secret that is missing is never fixed by committing one: the sanctioned
shape is an ExternalSecret over a Vault path, which a human seeds.

---

## Metrics

Prometheus text exposition on `GET /metrics`, unauthenticated.

| Metric                                      | Read it as                                                                       |
| ------------------------------------------- | -------------------------------------------------------------------------------- |
| `ai_sre_relay_investigations_run_total`     | Alerts investigated                                                              |
| `ai_sre_relay_investigations_total`         | Finished investigations, by `result`: `ok` or `failed`                           |
| `ai_sre_relay_jira_upsert_failures_total`   | Alerts whose ticket could not be filed or updated                                |
| `ai_sre_relay_repeats_skipped_total`        | Repeat notifications absorbed by an open ticket                                  |
| `ai_sre_relay_tickets_auto_closed_total`    | Tickets the relay transitioned to Done after their alert stayed resolved         |
| `ai_sre_relay_repo_rejections_total`        | Remediations dropped at the repository allowlist                                 |
| `ai_sre_relay_path_rejections_total`        | Remediations dropped at the path allowlist or because nothing reconciles them    |
| `ai_sre_relay_content_rejections_total`     | Remediations dropped for their body: a Secret manifest or placeholder credential |
| `ai_sre_relay_unverified_rejections_total`  | Remediations dropped for not citing a live read that shows the defect            |
| `ai_sre_relay_branches_skipped_total`       | Remediations dropped because the ticket's PR branch existed                      |
| `ai_sre_relay_branches_orphaned_total`      | Branches found with no pull request — a previous run failed mid-way              |
| `ai_sre_relay_ticket_reopens_total`         | Closes that raced a re-fire and were undone, by `result` — `failed` is terminal  |
| `ai_sre_relay_fingerprints_untracked_total` | Alerts past the tracking ceiling; each loses repeat suppression and auto-close   |
| `ai_sre_relay_alerts_rejected_total`        | Refusal responses (503) — retry pressure, not distinct alerts                    |

---

## Runbook: a remediation was dropped

Each refusal logs at Error with the proposed repo, file path and issue, and
ticks one counter. Read the counter to know which guard, the log line to know
why.

- **`ai_sre_relay_path_rejections_total`** — the proposal aimed at a file
  nothing reconciles. The error names the reason: outside the globs, on the
  denylist, a release not listed in its tenant.yaml, or a file not on `main`.
  A steady rate means the model is guessing layouts again; the prompt's
  layout section in `patch.go` is the place to look.
- **`ai_sre_relay_content_rejections_total`** — the body was a Secret manifest,
  carried a placeholder credential, or was not YAML. Nothing to retry: the
  change itself was wrong. If the alert really is a missing Secret, check the
  ExternalSecret and the Vault path it reads.
- **`ai_sre_relay_unverified_rejections_total`** — the proposal could not quote
  a live read showing the defect. The log carries `live_reads`: `0` means
  Holmes returned no successful tool calls, so nothing could be verified;
  a nonzero count means the model cited a read that did not show what it
  claimed, which is the case this guard exists for.

---

## Runbook: a ticket is not closing

Work down this list; each step distinguishes two states that look identical
from the Jira board alone.

1. **`ai_sre_relay_tickets_auto_closed_total` is flat while investigations keep
   landing.** The relay is not being told anything resolved. Check
   `send_resolved` on the `ai-sre` receiver first — it is the only dependency
   outside this service.
2. **Logs show `alert resolved; ticket close pending` but never
   `ticket closed`.** The grace window has not elapsed (the line carries
   `resolved_at` and `grace`), or the sweep is failing. A failing sweep logs
   at Error — `pending close failed` or `ticket state unreadable` — naming
   the issue and the Jira error, and retries on the next pass.
3. **Logs show `alert re-fired inside the close grace period`.** Working as
   intended: the condition came back. The ticket is the right place for it.
4. **Logs show `pending close dropped: ticket is already closed`.** A human got
   there first; the relay left the ticket alone.
5. **Nothing at all for the fingerprint.** After a restart, look for
   `restored a pending close from its ticket`. Without it, something followed
   the resolve note on the ticket, the ticket is held for a human, or the relay
   stopped before it could write the note. Close such a ticket by hand. `restoring
pending closes failed` means Jira could not be read; the scan is retried.
6. **Logs show `pending close dropped: the ticket was touched`.** A comment or
   status change after the resolve note called off a restored close.

The relay's Jira workflow transitions are resolved by target **status
category**, never by transition id — both the close and the reopen path pick
the first transition whose target sits on the wanted side of Done. A workflow
with no reachable Done transition surfaces as a `no Done transition available`
error and the close is retried on the next sweep.

---

## Development

```bash
npx nx run ai-sre-relay:build     # compile
npx nx run ai-sre-relay:test      # unit tests
npx nx run ai-sre-relay:lint      # vet
```

Or directly, from `apps/backend/ai-sre-relay`: `go build ./...`,
`go test ./... -race`. The Nx `test` target sets `race: true`, so the detector
runs in CI as well as locally — the sweep runs on its own goroutine and shares
the tracking map with the dispatcher workers.
