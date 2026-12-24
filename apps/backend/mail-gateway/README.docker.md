# jdwlabs/mail-gateway

**Outbox mail delivery** for the jdwlabs platform.

## What it is

A Go service that delivers the mail requested in a Postgres outbox, at most one
hand-off per message id, inside a daily and monthly send budget. Built on
distroless, running as a numeric non-root uid.

Configuration and the delivery guarantee are documented in the
[source README](https://github.com/jdwlabs/apps/tree/main/apps/backend/mail-gateway).

## Exposed ports

| Port   | Purpose                |
| ------ | ---------------------- |
| `8080` | Health probes, metrics |

## License

PolyForm Noncommercial 1.0.0
