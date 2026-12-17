package main

import (
	"io"
	"net/http"
	"time"
)

// The health listener (-health-listen, :8081 by default) answers the liveness
// probe. It is outside the connection cap: while a flood holds every slot of
// the main listener, the main port's /healthz is not answered (readiness takes
// the pod out of the Service until the flood drains), but the process is fine
// and must not be restarted for it. It is meant for the kubelet only: not in
// the Service, not logged, and it answers nothing but /healthz.
const (
	healthPath              = "/healthz"
	healthReadHeaderTimeout = 2 * time.Second
	healthTimeout           = 2 * time.Second
	healthIdleTimeout       = 10 * time.Second
	healthMaxHeaderBytes    = 4 << 10
)

// healthServer answers GET and HEAD /healthz with "ok", anything else with 404
// (except OPTIONS *, which net/http answers itself with an empty 200).
func healthServer() *http.Server {
	return &http.Server{
		Handler:           http.HandlerFunc(healthz),
		ReadHeaderTimeout: healthReadHeaderTimeout,
		ReadTimeout:       healthTimeout,
		WriteTimeout:      healthTimeout,
		IdleTimeout:       healthIdleTimeout,
		MaxHeaderBytes:    healthMaxHeaderBytes,
	}
}

func healthz(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != healthPath || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		http.NotFound(w, r)

		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/plain")
	h.Set("Content-Length", "2")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)

	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, "ok")
	}
}
