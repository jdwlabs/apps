package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"libs/backend/shared/servicehttp"
	"libs/backend/shared/util"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

type MicroFrontend struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	RemoteName  string `json:"remoteName"`
	ModuleName  string `json:"moduleName"`
	URL         string `json:"url"`
	Icon        string `json:"icon"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

type Config struct {
	Remotes        map[string]string `json:"remotes"`
	MicroFrontends []MicroFrontend   `json:"microFrontends"`
}

var config Config

type envGetter interface {
	getEnvOrDefault(key, fallback string) string
}

type realEnv struct{}

func (e realEnv) getEnvOrDefault(key, fallback string) string {
	return util.GetEnvOrDefault(key, fallback)
}

func rootHandler(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, err := fmt.Fprintf(w, "Service Discovery is up and running")
	if err != nil {
		return
	}
}

func healthHandler(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, err := fmt.Fprintf(w, "Service is healthy")
	if err != nil {
		return
	}
}

func remotesHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	remotes := config.Remotes
	// A nil map/slice marshals to JSON null, which clients cannot distinguish
	// from a populated response until they dereference it.
	if remotes == nil {
		remotes = map[string]string{}
	}
	err := json.NewEncoder(w).Encode(remotes)
	if err != nil {
		return
	}
}

func versionHandler(envGetter envGetter) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		version := envGetter.getEnvOrDefault("SD_VERSION", "local")
		w.Header().Set("Content-Type", "application/json")
		_, err := fmt.Fprintf(w, `{"version": "%s"}`, version)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprintf(w, `{"error": "Unable to fetch version"}`)
		}
	}
}

func microFrontendsHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	microFrontends := config.MicroFrontends
	if microFrontends == nil {
		microFrontends = []MicroFrontend{}
	}
	err := json.NewEncoder(w).Encode(microFrontends)
	if err != nil {
		http.Error(w, "Unable to fetch micro frontends", http.StatusInternalServerError)
	}
}

func initServer(envGetter envGetter) *http.Server {
	port := envGetter.getEnvOrDefault("SD_PORT", "9000")
	router := http.NewServeMux()
	registerRoutes(router, envGetter)

	return &http.Server{
		Addr:    ":" + port,
		Handler: traced(util.Logging(corsPolicy(envGetter).Handler(router))),
	}
}

// corsPolicy defaults to the production origins so that a deployment which sets
// nothing is never open to localhost or third-party pages.
func corsPolicy(envGetter envGetter) servicehttp.CORS {
	patterns := envGetter.getEnvOrDefault("SD_CORS_ALLOWED_ORIGIN_PATTERNS", "https://*.jdwlabs.com")
	var origins []string
	for _, pattern := range strings.Split(patterns, ",") {
		if trimmed := strings.TrimSpace(pattern); trimmed != "" {
			origins = append(origins, trimmed)
		}
	}
	return servicehttp.CORS{
		AllowedOriginPatterns: origins,
		AllowedMethods:        []string{http.MethodGet, http.MethodHead, http.MethodPost},
		AllowedHeaders:        []string{"Accept", "Content-Type", "X-Requested-With"},
	}
}

func loadConfig(envGetter envGetter) {
	configPath := envGetter.getEnvOrDefault("SD_CONFIG_PATH", "config.json")
	file, err := os.Open(configPath)
	if err != nil {
		log.Printf("Error loading config file at %s: %+v. Using default config.", configPath, err)
		return
	}
	defer func(file *os.File) {
		err := file.Close()
		if err != nil {
			log.Printf("Error closing config file: %+v", err)
		}
	}(file)

	decoder := json.NewDecoder(file)
	err = decoder.Decode(&config)
	if err != nil {
		log.Printf("Error decoding config: %+v. Using default config.", err)
	}
}

func registerRoutes(router *http.ServeMux, envGetter envGetter) {
	router.HandleFunc("GET /", tracedRoute("GET /", rootHandler))
	router.HandleFunc("GET /health", tracedRoute("GET /health", healthHandler))
	router.HandleFunc("GET /version", tracedRoute("GET /version", versionHandler(envGetter)))
	// Without a route of its own this path falls through to the greeting and answers
	// 200 with no version in it, so a rollout wait could not tell two builds apart.
	router.HandleFunc("GET /actuator/info", tracedRoute("GET /actuator/info",
		servicehttp.BuildInfo(envGetter.getEnvOrDefault("SD_VERSION", "")).ServeHTTP))
	router.HandleFunc("GET /api/remotes", tracedRoute("GET /api/remotes", remotesHandler))
	router.HandleFunc("GET /api/micro-frontends", tracedRoute("GET /api/micro-frontends", microFrontendsHandler))
}

func main() {
	loadConfig(realEnv{})

	// Every error here is a bad OTEL_* value, not a collector that happens to be
	// down: the exporters do not dial at construction time, so an unreachable
	// collector still starts clean and stays a fail-open observability problem.
	// Carrying on with a misconfigured value instead drops spans while every
	// probe stays green, which is undebuggable from the outside.
	shutdownTracing, err := initTracing(context.Background(), realEnv{})
	if err != nil {
		log.Fatalf("Tracing setup failed: %+v", err)
	}

	server := initServer(realEnv{})

	go func() {
		slog.Info("Starting server on port " + server.Addr)
		if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("HTTP server error: %+v", err)
		}
		slog.Info("Stopped serving new connections")
	}()

	stopChan := make(chan os.Signal, syscall.SIGTERM)
	signal.Notify(stopChan, syscall.SIGINT, syscall.SIGTERM)
	<-stopChan
	slog.Info("Shutting down server...")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := server.Shutdown(ctx); err != nil {
		log.Fatalf("Server shutdown failed: %+v", err)
	}

	// After the server stops, so spans from in-flight requests are batched
	// before the exporter is torn down.
	if err := shutdownTracing(ctx); err != nil {
		log.Printf("Tracing shutdown failed: %+v", err)
	}
	slog.Info("Server shutdown successfully")
}
