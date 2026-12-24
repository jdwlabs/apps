package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schemaSQL string

const (
	statusPending = "pending"
	statusSending = "sending"
	statusSent    = "sent"
	statusFailed  = "failed"
	statusUnknown = "unknown"

	windowDay   = "day"
	windowMonth = "month"
)

var statuses = []string{statusPending, statusSending, statusSent, statusFailed, statusUnknown}

// Limits are the most messages that may be handed to the provider per UTC day
// and per UTC calendar month. Both must be at least 1.
type Limits struct {
	Daily   int
	Monthly int
}

type budgetPeriod struct {
	window string
	key    string
	limit  int
	resets time.Time
}

func (l Limits) periods(now time.Time) []budgetPeriod {
	now = now.UTC()
	year, month, day := now.Date()
	return []budgetPeriod{
		{windowDay, "day:" + now.Format("2006-01-02"), l.Daily, time.Date(year, month, day+1, 0, 0, 0, 0, time.UTC)},
		{windowMonth, "month:" + now.Format("2006-01"), l.Monthly, time.Date(year, month+1, 1, 0, 0, 0, 0, time.UTC)},
	}
}

// Claim is one message this consumer alone may hand to the provider.
type Claim struct {
	MessageID  string
	Recipient  string
	TemplateID string
	Locale     string
	Data       []byte
	CreatedAt  time.Time
	// Attempts counts this one.
	Attempts int

	token   string
	periods []budgetPeriod
}

type exhaustedError struct{ period budgetPeriod }

func (e exhaustedError) Error() string { return "the " + e.period.window + " budget is used up" }

// Outbox is the Postgres side of delivery. Every transition out of "sending" is
// conditional on the claim token, so a consumer that lost its claim cannot
// overwrite what happened afterwards.
type Outbox struct {
	pool *pgxpool.Pool
}

// ApplySchema creates the tables if they are missing. It changes nothing that
// already exists.
func (o *Outbox) ApplySchema(ctx context.Context) error {
	return pgx.BeginFunc(ctx, o.pool, func(tx pgx.Tx) error {
		// Concurrent IF NOT EXISTS statements can still collide in the catalog.
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext('mail.schema'))"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, schemaSQL)
		return err
	})
}

// Claim takes the oldest due message and reserves budget for it in the same
// transaction. It returns a nil claim when nothing may be sent. When a budget
// is used up it also marks the waiting messages deferred and reports how many
// were newly marked, and for which window.
func (o *Outbox) Claim(ctx context.Context, now time.Time, lease time.Duration, limits Limits) (claim *Claim, deferred int64, window string, err error) {
	next := Claim{token: rand.Text(), periods: limits.periods(now)}
	err = pgx.BeginFunc(ctx, o.pool, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx, `
			SELECT message_id, recipient, template_id, locale, data, created_at, attempts + 1
			FROM mail.outbox
			WHERE status = 'pending' AND next_attempt_at <= $1
			ORDER BY next_attempt_at, created_at
			FOR UPDATE SKIP LOCKED
			LIMIT 1`, now)
		if err := row.Scan(&next.MessageID, &next.Recipient, &next.TemplateID, &next.Locale, &next.Data, &next.CreatedAt, &next.Attempts); err != nil {
			return err
		}
		for _, period := range next.periods {
			tag, err := tx.Exec(ctx, `
				INSERT INTO mail.budget AS b (period, used) VALUES ($1, 1)
				ON CONFLICT (period) DO UPDATE SET used = b.used + 1 WHERE b.used < $2`,
				period.key, period.limit)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return exhaustedError{period}
			}
		}
		_, err := tx.Exec(ctx, `
			UPDATE mail.outbox
			SET status = 'sending', attempts = $2, claim_token = $3, lease_until = $4, deferred_until = NULL
			WHERE message_id = $1`, next.MessageID, next.Attempts, next.token, now.Add(lease))
		return err
	})

	var exhausted exhaustedError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, 0, "", nil
	case errors.As(err, &exhausted):
		tag, err := o.pool.Exec(ctx, `
			UPDATE mail.outbox SET deferred_until = $2
			WHERE status = 'pending' AND next_attempt_at <= $1 AND deferred_until IS DISTINCT FROM $2`,
			now, exhausted.period.resets)
		if err != nil {
			return nil, 0, "", fmt.Errorf("mark deferred: %w", err)
		}
		return nil, tag.RowsAffected(), exhausted.period.window, nil
	case err != nil:
		return nil, 0, "", fmt.Errorf("claim: %w", err)
	}
	return &next, 0, "", nil
}

// MarkSent records a delivery. It also applies to a claim already given up as
// unknown, since a success that arrives late settles the question.
func (o *Outbox) MarkSent(ctx context.Context, claim *Claim, providerMessageID string, now time.Time) error {
	tag, err := o.pool.Exec(ctx, `
		UPDATE mail.outbox
		SET status = 'sent', provider_message_id = $3, sent_at = $4, data = '{}', lease_until = NULL, last_error = NULL
		WHERE message_id = $1 AND claim_token = $2 AND status IN ('sending', 'unknown')`,
		claim.MessageID, claim.token, providerMessageID, now)
	if err == nil && tag.RowsAffected() == 0 {
		return errors.New("the claim is no longer held")
	}
	return err
}

// Release records an attempt the provider did not accept, as pending again at
// retryAt or as failed for good, and returns the reserved budget.
func (o *Outbox) Release(ctx context.Context, claim *Claim, status, reason string, retryAt time.Time) error {
	return pgx.BeginFunc(ctx, o.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE mail.outbox
			SET status = $3, last_error = $4, next_attempt_at = $5, claim_token = NULL, lease_until = NULL
			WHERE message_id = $1 AND claim_token = $2 AND status IN ('sending', 'unknown')`,
			claim.MessageID, claim.token, status, reason, retryAt)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		for _, period := range claim.periods {
			if _, err := tx.Exec(ctx, "UPDATE mail.budget SET used = used - 1 WHERE period = $1 AND used > 0", period.key); err != nil {
				return err
			}
		}
		return nil
	})
}

// MarkUnknown parks a message the provider may or may not have. The budget
// stays spent.
func (o *Outbox) MarkUnknown(ctx context.Context, claim *Claim, reason string) error {
	_, err := o.pool.Exec(ctx, `
		UPDATE mail.outbox SET status = 'unknown', last_error = $3, lease_until = NULL
		WHERE message_id = $1 AND claim_token = $2 AND status = 'sending'`,
		claim.MessageID, claim.token, reason)
	return err
}

// ParkExpired moves claims whose consumer died to unknown. Nobody can tell
// whether it died before or after handing the message over, so it is not sent
// again.
func (o *Outbox) ParkExpired(ctx context.Context, now time.Time) (int64, error) {
	tag, err := o.pool.Exec(ctx, `
		UPDATE mail.outbox SET status = 'unknown', last_error = 'lease expired', lease_until = NULL
		WHERE status = 'sending' AND lease_until < $1`, now)
	return tag.RowsAffected(), err
}

type snapshot struct {
	byStatus map[string]int
	deferred int
	used     map[string]int
}

func (o *Outbox) Snapshot(ctx context.Context, now time.Time, limits Limits) (snapshot, error) {
	state := snapshot{byStatus: map[string]int{}, used: map[string]int{}}
	rows, err := o.pool.Query(ctx, `
		SELECT status, count(*), count(*) FILTER (WHERE status = 'pending' AND deferred_until > $1)
		FROM mail.outbox GROUP BY status`, now)
	if err != nil {
		return state, err
	}
	var status string
	var count, deferred int
	if _, err := pgx.ForEachRow(rows, []any{&status, &count, &deferred}, func() error {
		state.byStatus[status] = count
		state.deferred += deferred
		return nil
	}); err != nil {
		return state, err
	}
	for _, period := range limits.periods(now) {
		var used int
		err := o.pool.QueryRow(ctx, "SELECT used FROM mail.budget WHERE period = $1", period.key).Scan(&used)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return state, err
		}
		state.used[period.window] = used
	}
	return state, nil
}
