# finance-service

An empty starter for a ledger of income and expenses fed by pluggable
connectors. It holds no real data, connects to nothing, and is not released or
deployed. The design, and what is still only planned, is in
[the ADR](../../../docs/adr/0005-finance-ledger-and-data-intake.md).

| Path                      | Holds                                              |
| ------------------------- | -------------------------------------------------- |
| `ledger/`                 | Money, accounts, transactions, and the `Store`     |
| `connector/`              | The connector contract                             |
| `connector/connectortest` | The suite every connector must pass                |
| `connector/pretendbank`   | A made-up connector with fixed data                |
| `ingest/`                 | The one import path, which keeps repeats uncounted |

## Endpoints

`/health`, `/actuator/health`, `/actuator/info` and `/actuator/prometheus`.
Every other request gets 401. No endpoint reads the ledger; one must not be
added before authorization for it is designed.

## Storage

In memory only, behind `ledger.Store`. There is no database schema yet.

## Rules a connector follows

- Amounts are integers in micro-units (millionths) with an ISO 4217 currency.
- `Parse` is deterministic and stores nothing. An error rejects the whole input;
  a bad row is a `RowError`.
- No error, row error or warning quotes anything from the input.
- The connector's tests give `connectortest` made-up inputs and the exact
  records they must parse to, corrections and the row beside a bad one included.
- Never take, store or log an account number or a credential.
- Corrections and deletions are reported, then held for review by `ingest`.

An import names its source, the institution the data comes from, which is not
the connector's name. A row in another currency than its account is refused,
because converting it needs a dated rate.

Source names are compared without case or extra spacing. A file imported before
into the same account adds nothing by itself: a row of it that would is held for
review, as is a row without an id that looks like one from another file or page.
The one exception is a pending row, which the same id can still settle.

### What can still be counted twice

These are known, and nothing flags them:

- a transaction listed twice in one file, unless both rows carry the same id,
  because two equal rows can also be two real purchases
- a row that is worded, dated or priced differently in another file, such as by
  purchase date instead of posting date, if either copy has no id
- the same rows imported into another account
- a row whose source gives it a new id
- a row from the same institution under another name in another file, such as
  "Bank" and "Bank Inc", if both copies have an id

Settings: `FS_PORT` (8080), `FS_SHUTDOWN_TIMEOUT_SECONDS` (10), `APP_VERSION`.

```bash
nx test finance-service
nx lint finance-service
```
