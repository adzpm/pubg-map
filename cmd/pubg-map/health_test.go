package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestHealthz(t *testing.T) {
	t.Parallel()

	tests := []struct {
		method, target string
		status         int
		body           string
	}{
		{http.MethodGet, "/healthz", http.StatusOK, "ok"},
		{http.MethodHead, "/healthz", http.StatusOK, ""},
		{http.MethodGet, "/healthz?x=1", http.StatusOK, "ok"},
		{http.MethodPost, "/healthz", http.StatusNotFound, "404 page not found\n"},
		{http.MethodPut, "/healthz", http.StatusNotFound, "404 page not found\n"},
		{http.MethodOptions, "/healthz", http.StatusNotFound, "404 page not found\n"},
		{http.MethodGet, "/", http.StatusNotFound, "404 page not found\n"},
		{http.MethodGet, "/healthz/", http.StatusNotFound, "404 page not found\n"},
		{http.MethodGet, "/index.html", http.StatusNotFound, "404 page not found\n"},
	}

	for _, tt := range tests {
		w := httptest.NewRecorder()
		healthz(w, httptest.NewRequestWithContext(t.Context(), tt.method, tt.target, http.NoBody))

		if w.Code != tt.status || w.Body.String() != tt.body {
			t.Errorf("%s %s: %d %q, want %d %q", tt.method, tt.target, w.Code, w.Body, tt.status, tt.body)
		}

		if tt.status == http.StatusOK && w.Header().Get("Content-Length") != "2" {
			t.Errorf("%s %s: Content-Length %q", tt.method, tt.target, w.Header().Get("Content-Length"))
		}
	}
}

// TestHealthOutsideCap: with every slot of the main listener taken, the main
// port's /healthz is not answered, the health listener's is, and neither
// appears in the access log.
func TestHealthOutsideCap(t *testing.T) {
	t.Parallel()

	o := opts(t, freeAddr(t), 1)

	var accessLog bytes.Buffer

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() { done <- serve(ctx, o, &accessLog, slog.New(slog.DiscardHandler), time.Second) }()

	waitHealthy(t, o.healthListen)

	// the one slot: a keep-alive connection, answered once and left open
	held := dialAndAsk(t, o.listen)
	if err := readAnswer(t, held, 5*time.Second); err != nil {
		t.Fatal(err)
	}

	main := dialAndAsk(t, o.listen)
	if err := readAnswer(t, main, 300*time.Millisecond); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("main port with the cap full: got %v, want no answer", err)
	}

	for i := range 3 {
		if err := healthcheck(t.Context(), o.healthListen); err != nil {
			t.Fatalf("health port with the cap full, request %d: %v", i+1, err)
		}
	}

	held.Close()

	if err := readAnswer(t, main, 5*time.Second); err != nil {
		t.Fatalf("main port after the slot freed: %v", err)
	}

	main.Close()
	cancel()

	if err := <-done; err != nil {
		t.Fatalf("serve: %v", err)
	}

	if bytes.Contains(accessLog.Bytes(), []byte("healthz")) {
		t.Errorf("access log:\n%s", accessLog.String())
	}
}

// TestHealthShutdown: the health listener stops with the server, and an idle
// keep-alive connection to it does not hold the shutdown up.
func TestHealthShutdown(t *testing.T) {
	t.Parallel()

	o := opts(t, freeAddr(t), defaultMaxConns)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() { done <- serve(ctx, o, io.Discard, slog.New(slog.DiscardHandler), shutdownGrace) }()

	waitHealthy(t, o.healthListen)

	idle := dialAndAsk(t, o.healthListen)
	defer idle.Close()

	if err := readAnswer(t, idle, 5*time.Second); err != nil {
		t.Fatal(err)
	}

	start := time.Now()

	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(shutdownGrace):
		t.Fatal("serve did not return after the context was cancelled")
	}

	if d := time.Since(start); d > time.Second {
		t.Errorf("shutdown took %v with an idle health connection", d)
	}

	if err := healthcheck(t.Context(), o.healthListen); err == nil {
		t.Error("the health port answers after shutdown")
	}

	if _, err := (&net.Dialer{Timeout: time.Second}).DialContext(t.Context(), "tcp", o.healthListen); err == nil {
		t.Error("the health port accepts connections after shutdown")
	}
}
