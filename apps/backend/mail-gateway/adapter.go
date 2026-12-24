package main

import (
	"context"
	"errors"
)

// Message is one rendered mail, ready for any provider.
type Message struct {
	ID      string
	To      string
	Subject string
	Text    string
	HTML    string
}

// Adapter hands a message to a provider and returns the provider's id for it,
// which is what delivery webhooks are matched on.
//
// The error decides whether the message may be sent again, so an adapter must
// wrap ErrNotAccepted or ErrRejected only when it knows the provider does not
// hold the message. Any other error is treated as an unknown outcome and is
// never resent automatically.
// Errors are logged and stored, so they must not carry addresses, content or
// credentials.
type Adapter interface {
	Send(ctx context.Context, message Message) (providerMessageID string, err error)
}

var (
	// ErrNotAccepted is a temporary failure: the provider does not have the
	// message and a later attempt may succeed.
	ErrNotAccepted = errors.New("the provider did not accept the message")
	// ErrRejected is a permanent refusal: retrying cannot succeed.
	ErrRejected = errors.New("the provider rejected the message")
)
