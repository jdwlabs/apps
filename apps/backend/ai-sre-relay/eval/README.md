# Investigation evaluation

Measures whether the relay's investigator finds the real cause of an alert, and
what an investigation costs. Standard-library Python; no model acts as judge.

```bash
python3 evaluate.py replay     # grade the saved answers: free, seconds
python3 -m unittest            # grader, cost and privacy tests
```

Or `pnpm exec nx run ai-sre-relay:eval`, which runs both.

`replay` compares its grading with `results.json` and exits non-zero on any
difference. A failing case is not an error; a changed grade is. After changing a
case or the grader, review the output, run `replay --update`, and then
`pnpm exec prettier --write results.json`, which CI expects.

## Results

**3 of 15 saved answers pass** (replay, 2027-01-01). This is a small sample that
leans towards hard cases. A case passes only when the answer contains every
required finding and none of the forbidden claims.

The first count was 2 of 15. A second reader then checked the cases and rules.
Case 02 passes since then: it names the container limit and a possible leak, and
advising a higher limit for the time being is no wrong cause. Other rules were
corrected without changing a grade.

The 15 cases are not 15 separate causes, but 12. Cases 08, 09 and 11 share one
network fault, and cases 14 and 15 share one stuck save. Those two have different
rules because their alerts differ: 14 only says that the server is unreachable,
so the answer must find the stuck save. The alert of 15 already names the
missing resume, so the answer must add that the server hung. That makes 15 the
easier one, and it is one of the three passes.

Read this as a measure of these 15 answers, not of all investigations: see the
bias below.

The saved answers were given to the earlier, one-line question. The relay now
asks for a short answer and a full report (`../ask.txt`). The 3 of 15 is
therefore a baseline for the old question only: replay does not change, and
says nothing about how well the new question does. A live run grades what the
ticket would hold, the short answer included. No graded live run has been made
with the new question: five questions were asked of the real model and all five
answers came back in the new form, ungraded.

## How the cases were chosen

- Source: the alert tickets the relay filed, looking at the 100 most recent, for
  alerts between November and December 2026. Each holds the investigator's
  answer.
- A ticket qualified only if the real cause is recorded apart from that answer:
  an operator's closing note, a merged fix, or a follow-up bug ticket. One
  recorded cause is marked "likely" (case 09).
- One case per alert type. Where a ticket holds several answers, the case uses
  the one for the episode the recorded cause explains.
- **Bias:** causes tend to be written down when somebody had to dig further, so
  wrong and incomplete answers are probably over-represented.
- The rules were written by someone who had read the answers. They are based on
  the recorded cause, but this is not a blind evaluation.

## Case files

`cases/NN-name.md` is the saved answer; `cases/NN-name.json` holds the rules and
`source_of_truth`. Every pattern is a case-insensitive regular expression, and a
rule matches if any of its patterns does. Markdown `*` and backticks are ignored,
and wrapped lines of a paragraph or list item are joined first.

The answers are excerpts, not whole replies. Identifiers are replaced with
placeholders such as `<host>`, cuts are marked `[…]`, and some tables and
timelines are condensed to a sentence. Exact times and sizes, quoted log lines
and product names that tell something about the setup are put in general words.
Alert names lose their tenant or product prefixes.

Rule checks read words, not meaning. A correct answer in unexpected words fails,
and a wrong claim phrased a new way slips through. Read the answer before
trusting a changed grade.

These files are public. The privacy test refuses common patterns in the case
files: addresses, e-mail, URLs, DNS names, node and organisation names,
ticket keys, pod suffixes and secret-like strings. It cannot recognise free-form
names, nor exact times, sizes or quoted log lines, so read a new case before
committing it, and leave out alert texts. Put further names to refuse in
`EVAL_EXTRA_DENY` (a regular expression).

## Live mode

By hand only. It sends one request per case to the investigator, which spends
model capacity and runs read-only tool calls against the live estate.

```bash
python3 evaluate.py live --endpoint <base-url> --send
```

Before sending it prints the list price, if `--price-in` and `--price-out` give
one; the expected cost stays `unknown`, because no token counts are recorded.
`--case` limits the run.

Live scores are not comparable with replay: the saved alerts are over, so the
investigator sees a different cluster. By default only the alert name and
severity are sent, which is less than the relay sends. `--context FILE` supplies
real labels per case id, for example
`{"01-hypervisor-memory": {"alertname": "...", "namespace": "..."}}`. Accepted
keys are `alertname`, `severity`, `namespace`, `pod`, `kind`, `description`, `summary`, `action`, `runbook_url` and
`resolved_summary`;
anything else is refused. Give the real `alertname`: the saved names have lost
their prefixes. No fingerprint is sent. Keep that file, and any `--out` file,
out of the repository.

Both ask the question in `../ask.txt`, and each reply is cleaned as the relay
cleans it. One that is empty or only tool-call
markup is asked for once more, and then the case counts as without an answer. The
token counts of a retried case cover both requests.

## Cost

**Unknown.** No token count could be tied to an investigation, so none is given
and none is estimated. Checked on 2027-01-01:

| Place looked                 | What it holds                                              |
| ---------------------------- | ---------------------------------------------------------- |
| Relay logs                   | No token counts; the relay does not read response metadata |
| Investigator and proxy logs  | Request lines, no usage                                    |
| Proxy metrics in Prometheus  | None exported                                              |
| Local model server's metrics | Totals for one fallback backend, shared with other callers |

Which backend answered each saved case was not recorded either, and the
configured backends changed during the period.

The configured primary and first fallback are hosted free models, and the last
fallback is self-hosted, so they have no list price.

To get real numbers, the relay would need to log `metadata.usage` from each
investigator reply together with the backend that served it. Live mode already
records it when the reply carries it.

## CI

Not wired in. The `eval` target runs locally; CI would need
`nx affected -t eval` added to `.github/workflows/ci.yml`, on a runner with
Python 3.
