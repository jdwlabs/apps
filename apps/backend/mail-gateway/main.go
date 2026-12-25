// Command mail-gateway delivers the mail requested in the outbox.
//
// "mail-gateway preview" renders a template without sending anything.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"apps/backend/mail-gateway/templates"
)

const (
	pollInterval    = 2 * time.Second
	shutdownTimeout = 10 * time.Second
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))

	var err error
	if len(os.Args) > 1 && os.Args[1] == "preview" {
		err = preview(os.Args[2:], os.Stdout)
	} else {
		err = run()
	}
	if err != nil {
		slog.Error("the service could not run", "error", err)
		os.Exit(1)
	}
}

func run() error {
	config, err := configFromEnvironment(environment)
	if err != nil {
		return err
	}
	renderer, err := templates.New(config.LinkHosts)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, config.DatabaseURL)
	if err != nil {
		// The parse error can repeat the connection string and its password.
		return errors.New(envDatabaseURL + " is not a usable connection string")
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("reach the database: %w", err)
	}
	outbox := &Outbox{pool: pool}
	if config.ApplySchema {
		if err := outbox.ApplySchema(ctx); err != nil {
			return fmt.Errorf("apply the schema: %w", err)
		}
	}

	metrics := NewMetrics(config.Limits)
	worker := &Worker{
		Outbox: outbox, Adapter: &config.SMTP, Renderer: renderer,
		Limits: config.Limits, Metrics: metrics, Now: time.Now,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		worker.Run(ctx, pollInterval)
	}()

	err = serve(ctx, config.Address, newHandler(metrics, config.Version))
	stop()
	<-done
	return err
}

// newHandler serves only probes and metrics: requests arrive through the
// outbox, so there is no API to authenticate.
func newHandler(metrics *Metrics, version string) http.Handler {
	mux := http.NewServeMux()
	health := func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]string{"status": "UP"})
	}
	mux.HandleFunc("GET /health", health)
	mux.HandleFunc("GET /actuator/health", health)
	mux.HandleFunc("GET /actuator/info", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"build": map[string]string{"version": version}})
	})
	mux.Handle("GET /actuator/prometheus", metrics.Handler())
	return mux
}

func writeJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func serve(ctx context.Context, address string, handler http.Handler) error {
	server := &http.Server{Addr: address, Handler: handler, ReadHeaderTimeout: shutdownTimeout}
	failed := make(chan error, 1)
	go func() {
		slog.Info("listening", "address", address)
		if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			failed <- err
		}
	}()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	return server.Shutdown(shutdownCtx)
}

func preview(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("preview", flag.ContinueOnError)
	id := flags.String("template", templates.VerifyEmail, "template id")
	locale := flags.String("locale", "en", "locale")
	part := flags.String("part", "html", "html, text or subject")
	link := flags.String("link", "https://app.example.test/action?token=sample", "link shown in the mail")
	minutes := flags.Int("minutes", 30, "minutes until the link expires")
	if err := flags.Parse(args); err != nil {
		return err
	}
	renderer, err := templates.NewPreview(*link)
	if err != nil {
		return err
	}
	rendered, err := renderer.Render(*id, *locale, templates.Data{Link: *link, ExpiresInMinutes: *minutes})
	if err != nil {
		return err
	}
	content, ok := map[string]string{"html": rendered.HTML, "text": rendered.Text, "subject": rendered.Subject}[*part]
	if !ok {
		return errors.New("-part must be html, text or subject")
	}
	_, err = io.WriteString(out, content)
	return err
}
