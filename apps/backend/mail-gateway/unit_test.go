package main

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"strings"
	"testing"
	"time"
)

// scriptedSMTP answers each command from replies, keyed by verb; "." is the end
// of the message. An empty reply drops the connection.
func scriptedSMTP(t *testing.T, replies map[string]string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		lines := bufio.NewScanner(conn)
		answer := func(verb, fallback string) bool {
			reply, set := replies[verb]
			if !set {
				reply = fallback
			}
			if reply == "" {
				return false
			}
			_, err := conn.Write([]byte(reply + "\r\n"))
			return err == nil
		}
		answer("greeting", "220 ready")
		inData := false
		for lines.Scan() {
			line := lines.Text()
			if inData {
				if line == "." {
					inData = false
					if !answer(".", "250 queued") {
						return
					}
				}
				continue
			}
			verb, _, _ := strings.Cut(strings.ToUpper(line), " ")
			fallback := "250 ok"
			if verb == "DATA" {
				fallback = "354 go"
			}
			if !answer(verb, fallback) {
				return
			}
			inData = verb == "DATA" && replies["DATA"] == ""
		}
	}()
	return listener.Addr().String()
}

func TestSMTPOutcomes(t *testing.T) {
	const unknown = "unknown"
	for name, test := range map[string]struct {
		replies map[string]string
		want    any
	}{
		"accepted":                {nil, nil},
		"busy at rcpt":            {map[string]string{"RCPT": "451 later"}, ErrNotAccepted},
		"no such user":            {map[string]string{"RCPT": "550 no such user a@example.test"}, ErrRejected},
		"sender refused":          {map[string]string{"MAIL": "553 no"}, ErrNotAccepted},
		"content refused":         {map[string]string{".": "554 spam"}, ErrRejected},
		"deferred after data":     {map[string]string{".": "452 full"}, ErrNotAccepted},
		"no answer after data":    {map[string]string{".": ""}, unknown},
		"garbled after data":      {map[string]string{".": "what"}, unknown},
		"goodbye lost after send": {map[string]string{"QUIT": ""}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			adapter := &SMTPAdapter{
				Addr: scriptedSMTP(t, test.replies), Plaintext: true,
				From: &mail.Address{Address: "no-reply@example.test"},
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := adapter.Send(ctx, Message{ID: "a", To: "a@example.test", Subject: "s", Text: "t", HTML: "h"})
			switch test.want {
			case nil:
				if err != nil {
					t.Fatal(err)
				}
			case unknown:
				if err == nil || errors.Is(err, ErrNotAccepted) || errors.Is(err, ErrRejected) {
					t.Fatalf("got %v, want an unknown outcome", err)
				}
			default:
				if !errors.Is(err, test.want.(error)) {
					t.Fatalf("got %v, want %v", err, test.want)
				}
			}
			if err != nil && strings.Contains(err.Error(), "example.test") {
				t.Errorf("the error quotes the server: %v", err)
			}
		})
	}
}

func TestRecipientMustBeABareAddress(t *testing.T) {
	adapter := &SMTPAdapter{Addr: "127.0.0.1:1", From: &mail.Address{Address: "no-reply@example.test"}}
	for _, to := range []string{"", "a@example.test, b@example.test", "A <a@example.test>", "a@example.test\r\nBcc: b@example.test"} {
		if _, err := adapter.Send(context.Background(), Message{ID: "a", To: to}); !errors.Is(err, ErrRejected) {
			t.Errorf("%q: got %v, want ErrRejected", to, err)
		}
	}
}

func TestBackoffDoublesUpToTheCap(t *testing.T) {
	for attempts, want := range map[int]time.Duration{1: 30 * time.Second, 2: time.Minute, 4: 4 * time.Minute, 11: time.Hour} {
		if got := backoff(attempts); got != want {
			t.Errorf("attempt %d: %v, want %v", attempts, got, want)
		}
	}
}

func TestConfig(t *testing.T) {
	base := map[string]string{
		envDatabaseURL: "postgres://db/jdw", envSMTPAddr: "mail:1025",
		envMailFrom: "jdwlabs <no-reply@example.test>", envLinkAllowedHosts: "app.example.test, localhost:4200",
	}
	load := func(overrides map[string]string) (Config, error) {
		return configFromEnvironment(func(name string) string {
			if value, ok := overrides[name]; ok {
				return value
			}
			return base[name]
		})
	}

	config, err := load(nil)
	if err != nil {
		t.Fatal(err)
	}
	if config.Limits != (Limits{Daily: 100, Monthly: 3000}) || config.SMTP.Plaintext || len(config.LinkHosts) != 2 {
		t.Errorf("unexpected defaults: %+v", config)
	}
	for name, overrides := range map[string]map[string]string{
		"no database":   {envDatabaseURL: ""},
		"no allow-list": {envLinkAllowedHosts: ""},
		"bad sender":    {envMailFrom: "nobody"},
		"bad limit":     {envDailyLimit: "1oo"},
		"zero limit":    {envMonthlyLimit: "0"},
		"bad tls mode":  {envSMTPTLS: "off"},
	} {
		if _, err := load(overrides); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestProbesAndMetrics(t *testing.T) {
	handler := newHandler(NewMetrics(Limits{Daily: 100, Monthly: 3000}), "1.2.3")
	for path, want := range map[string]string{
		"/health":              `"status":"UP"`,
		"/actuator/health":     `"status":"UP"`,
		"/actuator/info":       `"version":"1.2.3"`,
		"/actuator/prometheus": `mail_gateway_budget_limit{window="month"} 3000`,
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if !strings.Contains(response.Body.String(), want) {
			t.Errorf("%s: %d, missing %s", path, response.Code, want)
		}
	}
}

func TestPreview(t *testing.T) {
	var out strings.Builder
	if err := preview([]string{"-template", "reset-password", "-part", "subject"}, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "Reset your password" {
		t.Errorf("got %q", out.String())
	}
}
