package main

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"testing"
	"time"
)

// TestConnectionCap: with the cap reached, connection cap+1 is not served until
// one of the others closes.
func TestConnectionCap(t *testing.T) {
	t.Parallel()

	const capacity = 3

	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	srv := httpServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))

	go func() { _ = srv.Serve(limitConns(ln, capacity)) }()

	t.Cleanup(func() { _ = srv.Close() })

	addr := ln.Addr().String()

	// keep-alive connections, each answered once and then left open
	held := make([]net.Conn, capacity)
	for i := range held {
		held[i] = dialAndAsk(t, addr)
		if err := readAnswer(t, held[i], 5*time.Second); err != nil {
			t.Fatalf("connection %d: %v", i+1, err)
		}
	}

	// the kernel completes the handshake, but the server does not accept it
	extra := dialAndAsk(t, addr)

	if err := readAnswer(t, extra, 300*time.Millisecond); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("connection %d over the cap: got %v, want no answer", capacity+1, err)
	}

	held[0].Close()

	if err := readAnswer(t, extra, 5*time.Second); err != nil {
		t.Fatalf("connection %d after one closed: %v", capacity+1, err)
	}
}

func dialAndAsk(t *testing.T, addr string) net.Conn {
	t.Helper()

	c, err := new(net.Dialer).DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { c.Close() })

	if _, err := io.WriteString(c, "GET /healthz HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
		t.Fatal(err)
	}

	return c
}

// readAnswer reads one answer from c within d: nil if it is a 200 "ok".
func readAnswer(t *testing.T, c net.Conn, d time.Duration) error {
	t.Helper()

	_ = c.SetReadDeadline(time.Now().Add(d))

	res, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}

	if res.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("answer %s %q", res.Status, body)
	}

	return nil
}

// TestLimitListenerCloseWhileFull: closing the listener ends an Accept that
// waits for a free slot (Shutdown with the cap reached).
func TestLimitListenerCloseWhileFull(t *testing.T) {
	t.Parallel()

	inner, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	ln := limitConns(inner, 1)

	c, err := new(net.Dialer).DialContext(t.Context(), "tcp", inner.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	first, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	done := make(chan error, 1)

	go func() {
		_, err := ln.Accept()
		done <- err
	}()

	time.Sleep(50 * time.Millisecond)
	ln.Close()

	select {
	case err := <-done:
		if !errors.Is(err, net.ErrClosed) {
			t.Errorf("Accept after Close: %v, want net.ErrClosed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Accept still waits after Close")
	}

	// a slot is given back once, however often the connection is closed
	first.Close()
	first.Close()

	if l, ok := ln.(*limitListener); !ok || len(l.slots) != 0 {
		t.Error("a slot is still taken after the only connection closed")
	}
}

// The wrapped connection keeps what net/http uses: sendfile and CloseWrite.
var (
	_ io.ReaderFrom                   = (*limitConn)(nil)
	_ interface{ CloseWrite() error } = (*limitConn)(nil)
)
