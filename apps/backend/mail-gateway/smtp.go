package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strings"
	"time"
)

// SMTPAdapter delivers through one SMTP server: Mailpit in development and CI.
type SMTPAdapter struct {
	Addr     string
	From     *mail.Address
	Username string
	Password string
	// Plaintext turns STARTTLS off. It exists for a local catch-all server;
	// otherwise a server that does not offer TLS is not sent to.
	Plaintext bool
}

func (a *SMTPAdapter) Send(ctx context.Context, message Message) (string, error) {
	recipient, err := bareAddress(message.To)
	if err != nil {
		return "", fmt.Errorf("%w: recipient is not a bare address", ErrRejected)
	}
	_, domain, _ := strings.Cut(a.From.Address, "@")
	messageID := "<" + message.ID + "@" + domain + ">"
	body, err := buildMIME(a.From, recipient, messageID, message, time.Now())
	if err != nil {
		return "", fmt.Errorf("%w: the message could not be encoded", ErrRejected)
	}

	host, _, err := net.SplitHostPort(a.Addr)
	if err != nil {
		return "", notAccepted("address", err)
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", a.Addr)
	if err != nil {
		return "", notAccepted("dial", err)
	}
	defer func() { _ = conn.Close() }()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return "", notAccepted("deadline", err)
		}
	}
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return "", notAccepted("greeting", err)
	}

	if !a.Plaintext {
		if err := client.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
			return "", notAccepted("starttls", err)
		}
	}
	// A refused login is a configuration fault rather than a fault of this
	// message, so it is retried however permanent the reply code says it is.
	if a.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", a.Username, a.Password, host)); err != nil {
			return "", notAccepted("auth", err)
		}
	}
	if err := client.Mail(a.From.Address); err != nil {
		return "", notAccepted("mail from", err)
	}
	if err := client.Rcpt(recipient); err != nil {
		return "", refusal("rcpt to", err)
	}
	writer, err := client.Data()
	if err != nil {
		return "", refusal("data", err)
	}
	// Without the closing terminator the server discards what it was given, so
	// a failure up to here cannot have delivered anything.
	if _, err := writer.Write(body); err != nil {
		return "", notAccepted("write", err)
	}
	// From here the server may hold the message even if its answer is lost.
	if err := writer.Close(); err != nil {
		var reply *textproto.Error
		if errors.As(err, &reply) && reply.Code >= 400 {
			return "", refusal("end of data", err)
		}
		return "", fmt.Errorf("no answer after the message was handed over: %s", describe(err))
	}
	// The message is accepted; a failed goodbye does not change that.
	_ = client.Quit()
	return messageID, nil
}

func notAccepted(step string, err error) error {
	return fmt.Errorf("%w: %s: %s", ErrNotAccepted, step, describe(err))
}

// refusal classifies a reply about this particular message.
func refusal(step string, err error) error {
	var reply *textproto.Error
	if errors.As(err, &reply) && reply.Code >= 500 {
		return fmt.Errorf("%w: %s: %s", ErrRejected, step, describe(err))
	}
	return notAccepted(step, err)
}

// describe keeps only the reply code of a server answer: the text is free-form
// and can quote the address or content, and these errors are logged and stored.
func describe(err error) string {
	var reply *textproto.Error
	if errors.As(err, &reply) {
		return fmt.Sprintf("smtp %d", reply.Code)
	}
	var network net.Error
	if errors.As(err, &network) && network.Timeout() {
		return "timeout"
	}
	return "connection error"
}

var errNotBareAddress = errors.New("not a bare address")

func bareAddress(value string) (string, error) {
	parsed, err := mail.ParseAddress(value)
	if err != nil || parsed.Address != value || strings.ContainsAny(value, "\r\n") {
		return "", errNotBareAddress
	}
	return parsed.Address, nil
}

func buildMIME(from *mail.Address, to, messageID string, message Message, now time.Time) ([]byte, error) {
	if strings.ContainsAny(message.Subject, "\r\n") {
		return nil, errors.New("the subject spans lines")
	}
	var body bytes.Buffer
	parts := multipart.NewWriter(&body)

	var out bytes.Buffer
	for _, header := range [][2]string{
		{"From", from.String()},
		{"To", to},
		{"Subject", mime.QEncoding.Encode("utf-8", message.Subject)},
		{"Date", now.Format(time.RFC1123Z)},
		{"Message-ID", messageID},
		{"MIME-Version", "1.0"},
		{"Content-Type", mime.FormatMediaType("multipart/alternative", map[string]string{"boundary": parts.Boundary()})},
	} {
		out.WriteString(header[0] + ": " + header[1] + "\r\n")
	}
	out.WriteString("\r\n")

	// Plain text first: a client shows the last alternative it understands.
	for _, part := range [][2]string{{"text/plain", message.Text}, {"text/html", message.HTML}} {
		writer, err := parts.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {part[0] + "; charset=utf-8"},
			"Content-Transfer-Encoding": {"quoted-printable"},
		})
		if err != nil {
			return nil, err
		}
		encoder := quotedprintable.NewWriter(writer)
		if _, err := io.WriteString(encoder, part[1]); err != nil {
			return nil, err
		}
		if err := encoder.Close(); err != nil {
			return nil, err
		}
	}
	if err := parts.Close(); err != nil {
		return nil, err
	}
	out.Write(body.Bytes())
	return out.Bytes(), nil
}
