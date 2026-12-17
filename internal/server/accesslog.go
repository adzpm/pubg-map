package server

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// recorder remembers the status and the body bytes of an answer for the log.
type recorder struct {
	http.ResponseWriter

	status int
	bytes  int64
}

func (rw *recorder) WriteHeader(status int) {
	if rw.status == 0 {
		rw.status = status
	}

	rw.ResponseWriter.WriteHeader(status)
}

func (rw *recorder) Write(b []byte) (int, error) {
	if rw.status == 0 {
		rw.status = http.StatusOK
	}

	n, err := rw.ResponseWriter.Write(b)
	rw.bytes += int64(n)

	return n, err
}

// ReadFrom hands a whole body to the connection's own ReadFrom, so a file goes
// out with sendfile instead of through a 32 KiB copy buffer per answer.
func (rw *recorder) ReadFrom(src io.Reader) (int64, error) {
	if rw.status == 0 {
		rw.status = http.StatusOK
	}

	n, err := io.Copy(rw.ResponseWriter, src)
	rw.bytes += n

	return n, err
}

// Unwrap lets http.ResponseController reach the connection.
func (rw *recorder) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

// accessLog writes one line per request in nginx's "main" format, which is
// what the previous image logged, so whatever reads the pod logs keeps working:
//
//	addr - - [time] "request line" status body-bytes "referer" "user-agent" "x-forwarded-for"
type accessLog struct {
	mu sync.Mutex
	w  io.Writer
}

func newAccessLog(w io.Writer) *accessLog {
	return &accessLog{w: w}
}

const timeLocal = "02/Jan/2006:15:04:05 -0700"

func (l *accessLog) write(r *http.Request, rw *recorder, start time.Time) {
	addr, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		addr = r.RemoteAddr
	}

	status := rw.status
	if status == 0 {
		status = http.StatusOK
	}

	line := fmt.Sprintf("%s - - [%s] \"%s\" %d %d \"%s\" \"%s\" \"%s\"\n",
		addr,
		start.Format(timeLocal),
		escape(r.Method+" "+r.RequestURI+" "+r.Proto),
		status,
		rw.bytes,
		escape(headerOrDash(r, "Referer")),
		escape(headerOrDash(r, "User-Agent")),
		escape(headerOrDash(r, "X-Forwarded-For")),
	)

	l.mu.Lock()
	defer l.mu.Unlock()

	_, _ = io.WriteString(l.w, line)
}

func headerOrDash(r *http.Request, name string) string {
	if v := r.Header.Get(name); v != "" {
		return v
	}

	return "-"
}

// escape writes quotes, backslashes and bytes outside printable ASCII as \xHH,
// as nginx does, so a client cannot forge or break log lines.
func escape(s string) string {
	var b strings.Builder

	for i := range len(s) {
		c := s[i]
		if c == '"' || c == '\\' || c < 0x20 || c >= 0x7f {
			fmt.Fprintf(&b, `\x%02X`, c)

			continue
		}

		b.WriteByte(c)
	}

	return b.String()
}
