# ADR: the finance ledger, and how data gets into it

Status: accepted. The ledger, connector contract and import path described here
are in `apps/backend/finance-service`. Everything marked **planned** is not
built. The owner decided on 2027-01-01 how data comes in first (see
[Decision](#decision)).

## Problem

One person wants their income and expenses in one ledger without handing out
more access than needed. This repo is public, and the service holds no real
data, connects to nothing and is not released or deployed. The design has to be
agreed before any of that changes.

## Ledger

As built (`ledger/`):

- **Money** is a whole number of micro-units (millionths of the major unit) with
  a three-letter currency code, never a floating-point number. It is finer than
  cents so that sub-cent costs stay exact. Positive is money in, negative is
  money out. Currencies are never added together, and a row in another currency
  than its account is refused.
- **Account**: id, nickname, kind, currency, active. No account number field.
- **Transaction**: account, status (`pending`, `posted`, `void`), authorized and
  posted dates, amount, description, merchant, source (the institution),
  external id, and the import batch and row it came from.
- **Totals** add posted transactions only, per currency.
- **Reconciliation state** is the status plus a review queue. A possible
  duplicate, a reused id with different content, or a correction or deletion is
  held there and counts in no total.
- **Batch**: which connector, connector version and profile version imported
  what, when, and how many rows were accepted or rejected.
- **Storage** is memory only, behind `ledger.Store`. Nothing survives a restart.

**Planned**, not in the code:

- Categories (one per transaction, set by the user or by rules).
- Income and expense as a report. Today there is only the sign of the amount and
  a net total. Moves between the user's own accounts must be marked as transfers
  first, or both sides inflate income and expense.
- A way to decide a held item. Items can be held but not accepted or dismissed.
- Balance check against the statement's opening and closing balances, which a
  connector can already report but the import ignores.
- A database schema.

## Connector contract

As built (`connector/`):

- A connector describes itself (name, version, formats, capabilities) and
  `Parse`s input bytes into records. `Parse` is deterministic and stores nothing.
- An error rejects the whole input. A bad row is a row error, and the rest goes
  on. No error or warning quotes the input.
- A pulling connector also implements `Source.Fetch(cursor)`. Pages go through
  the same `Parse` and import path as a file. One pull is one batch, all or
  nothing, with a limit of 1000 pages.
- `ingest.Commit` is the only path into the ledger. Cost observations (non-cash
  costs) are part of the contract but refused there.
- Every connector must pass `connectortest`. The only one is `pretendbank`, with
  made-up data and no network.

## Counting once

As built (`ingest/`):

1. A row read before (same input digest, row number and account, same content)
   is skipped.
2. With an external id, the key is account + source + id. The same content is
   skipped, a pending row is settled by its posted one, and different content is
   held.
3. Without an id, a row matching another file or page on account, date, amount
   and description is held. Equal rows inside one input both count.
4. A file imported before adds nothing by itself.

Known limits. These are counted twice and nothing flags them:

- one transaction listed twice in one file, unless both rows have the same id
- a row worded, dated or priced differently in another file, if either copy has
  no id
- the same rows imported into another account
- a row whose source gives it a new id
- the same institution under two names, if both copies have an id

Also, a pending row whose posted version has another id stays pending for good.
It is in no total.

## Credentials (planned)

The service has no secret today. When a connector needs one:

- It lives in Vault. The service may only read it.
- A person creates it and writes it to Vault. It never goes in git, logs,
  errors, metrics, tickets or chat.
- Bank usernames and passwords are never taken or stored, only a provider's
  revocable read token. Such a token is itself a secret: it reads every linked
  account.

## Retention and deletion

As built: the input file is not kept, only its SHA-256 digest. Records, held
items, row readings and batches stay in memory until restart. Nothing deletes a
single record.

**Planned:**

- Keep records until the owner deletes them.
- One operation deletes an account, a source or everything, including held items
  and row readings, which repeat descriptions and amounts.
- Backups expire on a stated schedule, so a deletion is complete when the last
  backup holding it is gone.
- Delete an exported statement file once it is imported.
- Leaving a provider means revoking the token, deleting the connection there and
  removing the secret from Vault.

## Who may see the data

One person, the owner. No other user, no shared dashboard, and no ledger content
in logs, metrics, alerts, tickets, tests or agent sessions. A provider, if one is
used, also sees what passes through it.

As built, no endpoint reads the ledger: only health, info and metrics answer and
every other request gets 401.

## Before real data comes in (all planned)

1. Sign-in, and authorization that admits only the owner, on every route that
   touches the ledger.
2. Encryption in transit and at rest, backups included.
3. Backups, with a restore that has been tried.
4. No public route: reachable only from the private network.
5. The database, deletion and the review decision above.

## Options considered for getting data in

Facts from the providers' own pages, read 2027-01-01. Confirm before paying.

|                      | Statement files       | SimpleFIN Bridge                                                                  | Plaid                                                                          | Teller                |
| -------------------- | --------------------- | --------------------------------------------------------------------------------- | ------------------------------------------------------------------------------ | --------------------- |
| Price for one person | none                  | $1.50 a month or $15 a year, plus tax                                             | Trial free, 10 logins; paid rates only shown in its dashboard                  | unreliable, see below |
| Individual access    | yes                   | yes, up to 25 institutions                                                        | yes: Trial (new US and Canada teams) or pay as you go                          | unconfirmed           |
| Read-only            | a file can do nothing | protocol says read-only                                                           | transaction product reads; other products can do more                          | no, offers payments   |
| Bank login goes to   | the bank only         | MX, its subcontractor                                                             | the bank (OAuth banks) or Plaid                                                | not confirmed         |
| History              | what the bank exports | varies by bank; 90 days per request                                               | 90 days by default, 730 at most                                                | not confirmed         |
| Provider keeps       | nothing               | SimpleFIN no bank data; MX keeps it indefinitely                                  | as long as needed; may use de-identified data                                  | not confirmed         |
| Access ends when     | you stop exporting    | you disable the token, it stays well over 24 requests a day, or you are suspended | you disconnect, a password change (non-OAuth), or consent expires (some banks) | at its discretion     |

- **Statement files (CSV, OFX, QFX).** Manual, and only as fresh as the last
  export. No third party and no stored secret. CSV layouts differ per bank, so
  each needs a profile, and CSV often has no id, which leaves the weaker
  duplicate rules. OFX and QFX rows normally carry an id (`FITID`).
- **[SimpleFIN Bridge](https://beta-bridge.simplefin.org/)** fits `Source`
  with little code. [Privacy policy](https://beta-bridge.simplefin.org/info/privacy)
  (effective 2026-10-27): deleting a connection removes data from MX within two
  weeks; data can pass to a buyer of the business.
  [Security page](https://beta-bridge.simplefin.org/info/security): reports that
  on 2026-05-28 an MX bug may have shown up to 39 users each other's
  transactions and balances.
  [Developer guide](https://beta-bridge.simplefin.org/info/developers) and
  [protocol](https://www.simplefin.org/protocol.html): limits, and ids unique
  per account.
- **Plaid**: [billing](https://plaid.com/docs/account/billing/) (removing a
  login does not free a Trial slot),
  [history](https://plaid.com/docs/transactions/),
  [logins](https://plaid.com/docs/link/oauth/),
  [re-login](https://plaid.com/docs/link/update-mode/), and
  [privacy policy](https://plaid.com/legal/) (effective 2025-12-08), which says
  Plaid collects the bank username and password where the bank requires it.
  More setup than SimpleFIN.
- **Teller**: [its site](https://teller.io/) still offers 100 free live
  connections, but a
  [user's copy of its email](https://news.ycombinator.com/item?id=48841633) from
  July 2026 says the API product was being withdrawn. Not a sound base.
- **MX, Finicity, Akoya**: no self-service route to live data for a private
  person was found. Stripe Financial Connections is
  [for businesses](https://docs.stripe.com/financial-connections).
- **E-mail receipts.** They miss income and any purchase without a receipt,
  have a different layout per sender, and need read access to a mailbox, far
  more than the task needs. For Gmail that is a
  [restricted scope](https://developers.google.com/workspace/gmail/api/auth/scopes),
  though an app for your own account
  [needs no verification](https://support.google.com/cloud/answer/13464323).
  Useful later to annotate transactions, not as the source.

Not confirmed: which institutions each provider reaches and how well, how far
back any bank exports or serves, how often a bank forces a new sign-in, MX's own
data use, and the `FITID` rules in the OFX specification itself.

## Decision

Accept the ledger, contract and duplicate rules above as the base, and meet
every prerequisite before real data comes in.

The first real connector reads **statement files** that the owner exports from
the bank, OFX or QFX where offered and CSV otherwise. It adds no third party, no
bank token and no fee, and it proves the ledger on data that can be checked
against a statement.

SimpleFIN Bridge and Plaid were not chosen: both are automatic, but a third
party would hold the bank logins or the history. If exporting by hand proves too
much work, SimpleFIN Bridge is the first to reconsider, through `Source` and with
a new decision.

Each prerequisite, and the first import of real data, needs the owner's own
approval.

## Consequences

- Nothing real goes in until the prerequisites exist.
- Without ids in a file, the weaker duplicate rules will send more rows to
  review, so deciding a held item has to be built first, and an upload path needs
  the sign-in.
