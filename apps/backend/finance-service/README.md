# finance-service

An empty starter for a ledger of income and expenses fed by pluggable
connectors. It holds no real data, connects to nothing, and is not released or
deployed.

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
  a bad row is a `RowError` that quotes nothing from the row.
- Never take, store or log an account number or a credential.
- Corrections and deletions are reported, then held for review by `ingest`.

Settings: `FS_PORT` (8080), `FS_SHUTDOWN_TIMEOUT_SECONDS` (10), `APP_VERSION`.

```bash
nx test finance-service
nx lint finance-service
```
