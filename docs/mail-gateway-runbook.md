# mail-gateway runbook

Design and configuration:
[apps/backend/mail-gateway/README.md](../apps/backend/mail-gateway/README.md).

The service is not deployed yet, so no alert rules exist. These are the signals
to alert on:

| Signal                                                       | Meaning                                 |
| ------------------------------------------------------------ | --------------------------------------- |
| `increase(mail_gateway_unknown_total[15m]) > 0`              | A mail may or may not have been sent    |
| `increase(mail_gateway_failed_total[15m]) > 0`               | A mail was given up on                  |
| `mail_gateway_deferred_messages > 0`                         | A budget is used up and mail is waiting |
| `mail_gateway_budget_used / mail_gateway_budget_limit > 0.8` | A budget is close to used up            |
| `mail_gateway_outbox_messages{status="pending"}` rising      | Delivery is not keeping up              |

## See what needs attention

```sql
SELECT message_id, template_id, status, attempts, last_error, created_at
FROM mail.outbox
WHERE status IN ('failed', 'unknown')
ORDER BY created_at;
```

## An `unknown` message

The provider may already have it. Search the provider's log for the Message-ID
`<message_id@sender-domain>`.

- Delivered: `UPDATE mail.outbox SET status = 'sent', data = '{}' WHERE message_id = '...';`
- Not there: requeue it, as below. Requeueing without looking can send it twice.

A verification or reset link may have expired by then. In that case leave the
row and let the user ask again, which creates a new message id. A requeued row
whose link has expired fails again without being sent.

## Requeue

```sql
UPDATE mail.outbox
SET status = 'pending', attempts = 0, next_attempt_at = now(), claim_token = NULL, last_error = NULL
WHERE message_id = '...' AND status IN ('failed', 'unknown');
```

## Budget used up

Messages wait until 00:00 UTC, or the first of the month. Those whose link has
expired by then are not sent: they become `failed` with `the link expired before
the message could be sent`, and the user has to ask again.
To raise a limit, set `MG_DAILY_LIMIT` or `MG_MONTHLY_LIMIT` to what the
provider account really allows and restart. Waiting messages are picked up at
once.

`mail.budget` counts attempts that may have reached the provider. Its windows are
UTC and may not reset at the same moment as the provider's.
