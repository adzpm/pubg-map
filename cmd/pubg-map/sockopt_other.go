//go:build !linux

package main

import (
	"syscall"
	"time"
)

// setStallTimeout is Linux only (TCP_USER_TIMEOUT); the image runs on Linux,
// elsewhere the server runs for development.
func setStallTimeout(syscall.RawConn, time.Duration) error { return nil }
