package main

import (
	"net"
	"syscall"
	"testing"
	"time"
)

// TestStallTimeoutInherited: the accepted connections carry the listening
// socket's TCP_USER_TIMEOUT.
func TestStallTimeoutInherited(t *testing.T) {
	t.Parallel()

	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		return setStallTimeout(c, 7*time.Second)
	}}

	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	c, err := new(net.Dialer).DialContext(t.Context(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	accepted, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer accepted.Close()

	tc, ok := accepted.(*net.TCPConn)
	if !ok {
		t.Fatalf("accepted a %T", accepted)
	}

	raw, err := tc.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}

	var (
		ms   int
		gerr error
	)

	if err := raw.Control(func(fd uintptr) {
		ms, gerr = syscall.GetsockoptInt(int(fd), syscall.IPPROTO_TCP, tcpUserTimeout)
	}); err != nil {
		t.Fatal(err)
	}

	if gerr != nil || ms != 7000 {
		t.Errorf("TCP_USER_TIMEOUT of the accepted connection: %d ms (%v), want 7000", ms, gerr)
	}
}
