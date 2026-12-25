# mail-gateway

Delivers the mail other services request through a Postgres outbox, renders it
from templates and keeps sending inside a daily and monthly budget.

Only the SMTP adapter exists, which is meant for Mailpit in development and CI.
There is no provider adapter and no deployment yet.

## Requesting a mail

Insert a row in the same transaction as the change that calls for the mail:

```sql
INSERT INTO mail.outbox (message_id, recipient, template_id, locale, data)
VALUES ('verify-7f3c', 'someone@example.com', 'verify-email', 'en',
        '{"link": "https://app.example.com/verify?token=...", "expiresInMinutes": 30}')
ON CONFLICT (message_id) DO NOTHING;
```

`message_id` is the idempotency key: one id is one mail, however often it is
inserted. It may hold letters, digits, `.`, `_` and `-`, up to 128 characters,
and must be generated, never derived from a token or an address: it is logged. The
requester's database role needs `INSERT` on `mail.outbox`.

`expiresInMinutes` counts from the row's `created_at`, so insert the row when the
link is made. The mail states the time left when it is sent, and a link that has
expired by then is never sent.

## Delivery guarantee

SMTP has no idempotent hand-off, so exactly-once is not possible. The gateway
chooses **at most one automatic hand-off**:

| What happened                                | Result                        |
| -------------------------------------------- | ----------------------------- |
| The server took the message                  | `sent`                        |
| It refused temporarily, or was never reached | retried, 12 attempts in total |
| It refused permanently, or rendering failed  | `failed`                      |
| The link expired before it could be sent     | `failed`, never sent          |
| No answer after the message was handed over  | `unknown`, never resent       |
| The consumer died while holding the message  | `unknown`, never resent       |

No row is deleted. `failed` and `unknown` rows wait for a person; see the
[runbook](../../../docs/mail-gateway-runbook.md).

## Budget

Each attempt reserves one send from the UTC day and the UTC month, and gets it
back when the server did not take the message. When either is used up, waiting
messages stay `pending`, are counted as deferred and go out after the window
resets, unless their link has expired by then.

## Configuration

| Variable                | Default    | Purpose                                             |
| ----------------------- | ---------- | --------------------------------------------------- |
| `MG_DATABASE_URL`       | _required_ | libpq URL of the database holding the `mail` schema |
| `MG_SMTP_ADDR`          | _required_ | `host:port` of the SMTP server                      |
| `MG_MAIL_FROM`          | _required_ | Sender address                                      |
| `MG_LINK_ALLOWED_HOSTS` | _required_ | Comma-separated `host[:port]` a link may point at   |
| `MG_SMTP_TLS`           | `starttls` | `none` sends in the clear, for Mailpit only         |
| `MG_SMTP_USERNAME`      | —          | SMTP login                                          |
| `MG_SMTP_PASSWORD`      | —          | SMTP password                                       |
| `MG_DAILY_LIMIT`        | `100`      | Sends per UTC day                                   |
| `MG_MONTHLY_LIMIT`      | `3000`     | Sends per UTC month                                 |
| `MG_DB_APPLY_SCHEMA`    | unset      | `true` creates missing tables from `schema.sql`     |
| `MG_PORT`               | `8080`     | Probe and metrics port                              |

`/actuator/health` answers probes and `/actuator/prometheus` serves metrics.

## Run it locally

From the repository root:

```bash
docker compose -f apps/backend/mail-gateway/compose.yaml up -d
MG_DATABASE_URL='postgres://jdw:jdw@localhost:5432/jdw?sslmode=disable' \
MG_DB_APPLY_SCHEMA=true MG_SMTP_ADDR=localhost:1025 MG_SMTP_TLS=none \
MG_MAIL_FROM=no-reply@example.test MG_LINK_ALLOWED_HOSTS=localhost:4200 \
go run ./apps/backend/mail-gateway
```

## Templates

Preview without sending:

```bash
go run ./apps/backend/mail-gateway preview -template verify-email -part html > /tmp/mail.html
```

To add one:

1. Create `templates/files/<id>/<locale>/` with `subject.txt`, `body.html` and
   `body.txt`.
2. Add a new variable to `templates.Data`, with its validation in `Render`. Text
   chosen by a user needs care: mail clients turn an address inside it into a
   link, around the allow-list.
3. Add the id to `TestGolden`, run
   `go test ./apps/backend/mail-gateway/templates -update` and read the diff.

## Release

Not in `release.projects` in `nx.json`, so merging publishes nothing. Before
adding it, push a `mail-gateway-0.0.0` tag: the release job fails for every
project when a listed one has no tag.
