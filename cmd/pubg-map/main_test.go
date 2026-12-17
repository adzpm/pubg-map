package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// freeAddr returns a local address nobody listens on.
func freeAddr(t *testing.T) string {
	t.Helper()

	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	addr := ln.Addr().String()
	ln.Close()

	return addr
}

func site(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html>"), 0o644); err != nil {
		t.Fatal(err)
	}

	return dir
}

// opts serves a new site on addr, with the liveness listener on a free address.
func opts(t *testing.T, addr string, maxConns int) options {
	t.Helper()

	return options{listen: addr, healthListen: freeAddr(t), root: site(t), maxConns: maxConns}
}

func waitHealthy(t *testing.T, addr string) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for healthcheck(t.Context(), addr) != nil {
		if time.Now().After(deadline) {
			t.Fatal("server did not come up")
		}

		time.Sleep(10 * time.Millisecond)
	}
}

func TestServeAndShutDown(t *testing.T) {
	t.Parallel()

	addr := freeAddr(t)

	var accessLog bytes.Buffer

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	o := opts(t, addr, defaultMaxConns)

	go func() {
		done <- serve(ctx, o, &accessLog, slog.New(slog.DiscardHandler), shutdownGrace)
	}()

	waitHealthy(t, addr)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}

	b, _ := io.ReadAll(res.Body)
	res.Body.Close()

	if res.StatusCode != http.StatusOK || string(b) != "<!doctype html>" {
		t.Fatalf("GET /: %d %q", res.StatusCode, b)
	}

	// SIGTERM cancels the context: the server drains and serve returns cleanly
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(shutdownGrace + time.Second):
		t.Fatal("serve did not return after the context was cancelled")
	}

	if got := accessLog.String(); !strings.Contains(got, `"GET / HTTP/1.1" 200 15`) || strings.Contains(got, "/healthz") {
		t.Errorf("access log:\n%s", got)
	}

	if err := healthcheck(t.Context(), addr); err == nil {
		t.Error("healthcheck passes after shutdown")
	}
}

// A connection that is still busy when the grace is over is cut, and serve
// still returns cleanly: SIGTERM must not end in exit status 1.
func TestShutdownGraceOver(t *testing.T) {
	t.Parallel()

	addr := freeAddr(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	o := opts(t, addr, defaultMaxConns)

	go func() {
		done <- serve(ctx, o, io.Discard, slog.New(slog.DiscardHandler), 100*time.Millisecond)
	}()

	waitHealthy(t, addr)

	// half a request: the connection is active and stays so until ReadHeaderTimeout
	conn, err := new(net.Dialer).DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: x\r\n"); err != nil {
		t.Fatal(err)
	}

	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not return after the grace")
	}
}

func TestServeErrors(t *testing.T) {
	t.Parallel()

	log := slog.New(slog.DiscardHandler)

	missing := opts(t, freeAddr(t), 0)
	missing.root = filepath.Join(t.TempDir(), "missing")

	if err := serve(t.Context(), missing, io.Discard, log, time.Second); err == nil {
		t.Error("serve with a missing root succeeded")
	}

	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	if err := serve(t.Context(), opts(t, ln.Addr().String(), 0), io.Discard, log, time.Second); err == nil {
		t.Error("serve on a taken address succeeded")
	}

	// the main address is free, the health address is taken: neither serves
	taken := opts(t, freeAddr(t), 0)
	taken.healthListen = ln.Addr().String()

	if err := serve(t.Context(), taken, io.Discard, log, time.Second); err == nil {
		t.Error("serve with the health address taken succeeded")
	}

	if err := healthcheck(t.Context(), taken.listen); err == nil {
		t.Error("the main address answers although the health address was taken")
	}

	bad := opts(t, freeAddr(t), 0)
	bad.healthListen = "no-port"

	if err := serve(t.Context(), bad, io.Discard, log, time.Second); err == nil {
		t.Error("serve with a bad health address succeeded")
	}
}

func TestHealthcheck(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		handler http.HandlerFunc
		ok      bool
	}{
		{"ok", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") }, true},
		{"failing", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}

			srv := &http.Server{Handler: tt.handler, ReadHeaderTimeout: time.Second}

			go func() { _ = srv.Serve(ln) }()

			t.Cleanup(func() { srv.Close() })

			// ":port" (how the image runs it, from LISTEN) checks 127.0.0.1
			_, port, _ := net.SplitHostPort(ln.Addr().String())

			err = healthcheck(t.Context(), ":"+port)
			if (err == nil) != tt.ok {
				t.Errorf("healthcheck: %v, want ok=%v", err, tt.ok)
			}
		})
	}

	if err := healthcheck(t.Context(), freeAddr(t)); err == nil {
		t.Error("healthcheck with nothing listening passed")
	}

	if err := healthcheck(t.Context(), "no-port"); err == nil {
		t.Error("healthcheck with a bad address passed")
	}
}

func TestRunArguments(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"serve", "extra"},
		{"unknown"},
		{"-nope"},
		{"healthcheck", "-root", "x"},
		{"healthcheck", "-listen", freeAddr(t)},
		{"healthcheck", "-max-conns", "1"},
		{"healthcheck", "-health-listen", ":0"},
		{"-max-conns", "-1"},
		{"-max-conns", "x"},
	} {
		var stderr bytes.Buffer
		if err := run(t.Context(), args, io.Discard, &stderr); err == nil {
			t.Errorf("run %q succeeded", args)
		}
	}
}

func TestRunServes(t *testing.T) {
	t.Parallel()

	addr := freeAddr(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	args := []string{"-listen", addr, "-health-listen", freeAddr(t), "-root", site(t)}

	go func() {
		done <- run(ctx, args, io.Discard, io.Discard)
	}()

	waitHealthy(t, addr)

	if err := run(t.Context(), []string{"healthcheck", "-listen", addr}, io.Discard, io.Discard); err != nil {
		t.Errorf("healthcheck command: %v", err)
	}

	cancel()

	if err := <-done; err != nil {
		t.Errorf("run: %v", err)
	}
}

func TestEnvOr(t *testing.T) {
	t.Setenv("PUBG_MAP_TEST_ENV", "value")

	if got := envOr("PUBG_MAP_TEST_ENV", "fallback"); got != "value" {
		t.Errorf("envOr = %q", got)
	}

	t.Setenv("PUBG_MAP_TEST_ENV", "")

	if got := envOr("PUBG_MAP_TEST_ENV", "fallback"); got != "fallback" {
		t.Errorf("envOr with an empty value = %q", got)
	}
}

func TestMaxConnsFromEnv(t *testing.T) {
	t.Setenv("MAX_CONNS", "many")

	if err := run(t.Context(), []string{"-root", site(t)}, io.Discard, io.Discard); err == nil {
		t.Error("run with MAX_CONNS=many succeeded")
	}
}
