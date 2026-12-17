package main

import (
	"syscall"
	"time"
)

// tcpUserTimeout is TCP_USER_TIMEOUT of <linux/tcp.h>, which package syscall
// does not name.
const tcpUserTimeout = 0x12

// setStallTimeout makes the kernel drop a connection whose sent data has gone
// unacknowledged, or whose peer has kept its receive window closed, for d. The
// accepted connections inherit it from the listening socket. Without it, a
// connection net/http closed with data still unsent (a client that stopped
// reading) lingers in FIN_WAIT1 with its buffers for minutes, charged to the
// container's memory and no longer counted by the connection cap.
func setStallTimeout(c syscall.RawConn, d time.Duration) error {
	var err error

	if cerr := c.Control(func(fd uintptr) {
		err = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_TCP, tcpUserTimeout, int(d.Milliseconds()))
	}); cerr != nil {
		return cerr
	}

	return err
}
