package main

import (
	"net/http"

	"libs/backend/shared/servicehttp"
	"libs/backend/shared/util"
)

// newHandler serves the operational endpoints and nothing else. No route reads
// the ledger, and the router answers every unknown path with 401 because no
// layer here can authenticate a caller: closed until authorization is designed.
func newHandler(version string) (http.Handler, error) {
	metrics := servicehttp.NewMetrics()
	health := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"UP"}`))
	})

	router, err := servicehttp.NewRouter([]servicehttp.Route{
		{Method: http.MethodGet, Pattern: "/health", Handler: health},
		{Method: http.MethodGet, Pattern: "/actuator/health", Handler: health},
		{Method: http.MethodGet, Pattern: "/actuator/info", Handler: servicehttp.BuildInfo(version)},
		{Method: http.MethodGet, Pattern: "/actuator/prometheus", Handler: metrics.Handler()},
	})
	if err != nil {
		return nil, err
	}
	return servicehttp.SecurityHeaders(util.Logging(metrics.Middleware(router, router))), nil
}
