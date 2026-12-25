package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"apps/backend/mail-gateway/templates"
)

const (
	maxAttempts = 12
	firstRetry  = 30 * time.Second
	maxRetry    = time.Hour

	// The lease outlasts a send and the bookkeeping after it, so a live
	// consumer is never mistaken for a dead one.
	sendTimeout  = 30 * time.Second
	writeTimeout = 10 * time.Second
	writeRetries = 3
	lease        = 2 * time.Minute
)

// Worker moves messages from the outbox to the adapter, one at a time.
type Worker struct {
	Outbox   *Outbox
	Adapter  Adapter
	Renderer *templates.Renderer
	Limits   Limits
	Metrics  *Metrics
	Now      func() time.Time
}

// Run delivers until the context ends. A send already under way is finished and
// recorded first, so an ordinary restart parks nothing.
func (w *Worker) Run(ctx context.Context, poll time.Duration) {
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		w.observe(ctx)
		for ctx.Err() == nil {
			worked, err := w.ProcessOne(ctx)
			if err != nil {
				slog.Error("delivery could not proceed", "error", err)
				break
			}
			if !worked {
				break
			}
			w.observe(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Worker) observe(ctx context.Context) {
	state, err := w.Outbox.Snapshot(ctx, w.Now(), w.Limits)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("the outbox could not be measured", "error", err)
		}
		return
	}
	w.Metrics.observe(state)
}

// ProcessOne attempts at most one message and reports whether it found one to
// attempt.
func (w *Worker) ProcessOne(ctx context.Context) (bool, error) {
	parked, err := w.Outbox.ParkExpired(ctx, w.Now())
	if err != nil {
		return false, err
	}
	if parked > 0 {
		w.Metrics.unknown.Add(float64(parked))
		slog.Error("messages parked after their consumer stopped; delivery unconfirmed", "count", parked)
	}

	// A claim cancelled halfway through its commit could leave a message held
	// that no one goes on to send.
	claimCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	claim, deferred, window, err := w.Outbox.Claim(claimCtx, w.Now(), lease, w.Limits)
	if err != nil {
		return false, err
	}
	if deferred > 0 {
		w.Metrics.deferred.WithLabelValues(window).Add(float64(deferred))
		slog.Warn("send budget used up; messages deferred", "window", window, "count", deferred)
	}
	if claim == nil {
		return false, nil
	}
	w.deliver(context.WithoutCancel(ctx), claim)
	return true, nil
}

func (w *Worker) deliver(ctx context.Context, claim *Claim) {
	log := slog.With("messageId", claim.MessageID, "template", claim.TemplateID, "attempt", claim.Attempts)

	message, err := w.render(claim)
	if err != nil {
		w.Metrics.failed.Inc()
		log.Error("the message cannot be sent", "error", err)
		w.record(ctx, log, func(ctx context.Context) error {
			return w.Outbox.Release(ctx, claim, statusFailed, err.Error(), w.Now())
		})
		return
	}

	sendCtx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	providerID, err := w.Adapter.Send(sendCtx, message)

	switch {
	case err == nil:
		w.Metrics.sent.Inc()
		log.Info("sent", "providerMessageId", providerID)
		w.record(ctx, log, func(ctx context.Context) error {
			return w.Outbox.MarkSent(ctx, claim, providerID, w.Now())
		})
	case errors.Is(err, ErrRejected), errors.Is(err, ErrNotAccepted) && claim.Attempts >= maxAttempts:
		w.Metrics.failed.Inc()
		log.Error("delivery given up", "error", err)
		w.record(ctx, log, func(ctx context.Context) error {
			return w.Outbox.Release(ctx, claim, statusFailed, err.Error(), w.Now())
		})
	case errors.Is(err, ErrNotAccepted):
		w.Metrics.retried.Inc()
		log.Warn("delivery will be retried", "error", err)
		w.record(ctx, log, func(ctx context.Context) error {
			return w.Outbox.Release(ctx, claim, statusPending, err.Error(), w.Now().Add(backoff(claim.Attempts)))
		})
	default:
		w.Metrics.unknown.Inc()
		log.Error("delivery unconfirmed; the message will not be resent", "error", err)
		w.record(ctx, log, func(ctx context.Context) error {
			return w.Outbox.MarkUnknown(ctx, claim, err.Error())
		})
	}
}

func (w *Worker) render(claim *Claim) (Message, error) {
	var data templates.Data
	if err := json.Unmarshal(claim.Data, &data); err != nil {
		// The decoder's message can quote the value.
		return Message{}, errors.New("the data is not a valid template payload")
	}
	// A retry or a used-up budget can hold a message for longer than its link
	// lives. A dead link is given up on: the user asks again for a new one.
	data, err := data.Aged(w.Now().Sub(claim.CreatedAt))
	if err != nil {
		return Message{}, err
	}
	mail, err := w.Renderer.Render(claim.TemplateID, claim.Locale, data)
	if err != nil {
		return Message{}, err
	}
	return Message{ID: claim.MessageID, To: claim.Recipient, Subject: mail.Subject, Text: mail.Text, HTML: mail.HTML}, nil
}

// record retries the write that follows an attempt. If it never lands the row
// stays "sending" until its lease expires and is parked, never resent.
func (w *Worker) record(ctx context.Context, log *slog.Logger, write func(context.Context) error) {
	var err error
	for attempt := range writeRetries {
		if attempt > 0 {
			time.Sleep(time.Second)
		}
		writeCtx, cancel := context.WithTimeout(ctx, writeTimeout)
		err = write(writeCtx)
		cancel()
		if err == nil {
			return
		}
	}
	log.Error("the outcome could not be recorded", "error", err)
}

func backoff(attempts int) time.Duration {
	delay := firstRetry
	for range attempts - 1 {
		delay *= 2
		if delay >= maxRetry {
			return maxRetry
		}
	}
	return delay
}
