package main

import (
	"io"
	"net"
	"sync"
)

// limitListener accepts at most cap(slots) connections at a time. At the cap
// it stops accepting: further connections wait in the kernel's accept queue
// (the client sees an open connection that has not been answered yet), and the
// next one is accepted when a connection closes.
//
// The cap bounds the memory that stalled downloads take: each costs the
// container its kernel socket buffers, which GOMEMLIMIT cannot see, and without
// a cap a flood of them gets the pod OOM-killed. It does not bound everything:
// requests a client pipelines faster than they are read sit in the kernel's
// receive buffers outside it. The server is meant to sit behind a reverse proxy
// that sends one request per connection (traefik in production) and opens a
// connection only once it has the whole request. Exposed directly, the cap
// itself can be filled by cheap clients that connect and send nothing or
// trickle their headers, which starves everyone else; MAX_CONNS=0 turns it off.
type limitListener struct {
	net.Listener

	slots     chan struct{}
	closed    chan struct{}
	closeOnce sync.Once
}

func limitConns(ln net.Listener, n int) net.Listener {
	return &limitListener{Listener: ln, slots: make(chan struct{}, n), closed: make(chan struct{})}
}

func (l *limitListener) Accept() (net.Conn, error) {
	select {
	case l.slots <- struct{}{}:
	case <-l.closed:
		return nil, net.ErrClosed
	}

	c, err := l.Listener.Accept()
	if err != nil {
		<-l.slots

		return nil, err
	}

	return &limitConn{Conn: c, release: func() { <-l.slots }}, nil
}

func (l *limitListener) Close() error {
	err := l.Listener.Close()
	l.closeOnce.Do(func() { close(l.closed) })

	return err
}

// limitConn gives its slot back when it is closed (net/http closes every
// connection it accepted, however it ends).
type limitConn struct {
	net.Conn

	release func()
	once    sync.Once
}

func (c *limitConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)

	return err
}

// ReadFrom and CloseWrite pass through what net/http looks for on the
// connection: ReadFrom is how a file goes out with sendfile, CloseWrite how a
// connection is closed gracefully.
func (c *limitConn) ReadFrom(r io.Reader) (int64, error) {
	if rf, ok := c.Conn.(io.ReaderFrom); ok {
		return rf.ReadFrom(r)
	}

	return io.Copy(struct{ io.Writer }{c.Conn}, r)
}

func (c *limitConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}

	return nil
}
