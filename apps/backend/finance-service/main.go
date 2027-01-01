// Command finance-service is a starter for a finance ledger fed by pluggable
// connectors. It holds no data and connects to nothing.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, configFromEnvironment()); err != nil {
		slog.Error("the service stopped with an error", "error", err)
		os.Exit(1)
	}
}

func newServer(config Config, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              config.Address,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		// Or the server answers "OPTIONS *" with 200 without asking the handler.
		DisableGeneralOptionsHandler: true,
	}
}

func run(ctx context.Context, config Config) error {
	handler, err := newHandler(config.Version)
	if err != nil {
		return err
	}
	server := newServer(config, handler)

	failed := make(chan error, 1)
	go func() {
		slog.Info("listening", "address", server.Addr)
		if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			failed <- err
		}
	}()

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}

	// Detached from the cancelled context, or the drain would close in-flight
	// connections immediately.
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), config.ShutdownTimeout)
	defer cancel()
	return server.Shutdown(shutdownCtx)
}
