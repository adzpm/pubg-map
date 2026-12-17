package server

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync"
)

// Compression as nginx had it: level 6, for text types only (never WebP or
// JPEG, which are compressed already), for bodies of 256 bytes and more (below
// that the gzip framing eats the gain), with Vary: Accept-Encoding on every
// answer that could have been compressed, so a shared cache keeps both forms.
const (
	gzipLevel     = 6
	gzipMinLength = 256
)

var gzipTypes = map[string]bool{
	"text/html":                 true,
	"text/plain":                true,
	"text/css":                  true,
	"text/xml":                  true,
	"application/javascript":    true,
	"application/json":          true,
	"application/manifest+json": true,
	"image/svg+xml":             true,
}

// compressible reports whether a body of this type and size may be compressed.
func compressible(ctype string, size int64) bool {
	return gzipTypes[ctype] && size >= gzipMinLength
}

// acceptsGzip reports whether the answer to r may be compressed. Like nginx
// (gzip_http_version 1.1, gzip_proxied off): not for HTTP/1.0 clients, and not
// for requests that came through a proxy that says so in Via, which may not
// keep the two forms apart.
func acceptsGzip(r *http.Request) bool {
	if !r.ProtoAtLeast(1, 1) {
		return false
	}

	if _, proxied := r.Header["Via"]; proxied {
		return false
	}

	ae, ok := header(r, "Accept-Encoding")
	if !ok {
		return false
	}

	return acceptEncodingHasGzip(ae)
}

// acceptEncodingHasGzip is a port of nginx's ngx_http_gzip_accept_encoding: the
// first "gzip" token (any letter case) counts, unless its q-value is zero.
func acceptEncodingHasGzip(ae string) bool {
	var i int

	lower := strings.ToLower(ae)
	from := 0

	for {
		j := strings.Index(lower[from:], "gzip")
		if j < 0 {
			return false
		}

		i = from + j
		if i == 0 || lower[i-1] == ',' || lower[i-1] == ' ' {
			break
		}

		from = i + len("gzip")
	}

	rest := lower[i+len("gzip"):]

	for k := range len(rest) {
		switch rest[k] {
		case ',':
			return true
		case ' ':
		case ';':
			return quantityAllows(rest[k+1:])
		default:
			return false
		}
	}

	return true
}

// quantityAllows reads the parameters after "gzip;" and reports whether they
// leave it acceptable: only "q=<non-zero>" does.
func quantityAllows(params string) bool {
	for k := range len(params) {
		switch params[k] {
		case 'q':
			rest := params[k+1:]
			if len(rest) < 2 || rest[0] != '=' {
				return false
			}

			return gzipQuantity(rest[1:]) != 0
		case ' ':
		default:
			return false
		}
	}

	return true
}

// gzipQuantity is nginx's ngx_http_gzip_quantity: a q-value as a number that is
// zero for "0", "0.0", "0.000" and anything it cannot read.
func gzipQuantity(q string) int {
	if q == "" || (q[0] != '0' && q[0] != '1') {
		return 0
	}

	n := int(q[0]-'0') * 100
	if len(q) == 1 {
		return n
	}

	switch q[1] {
	case ',', ' ':
		return n
	case '.':
	default:
		return 0
	}

	digits := 0

	for _, c := range []byte(q[2:]) {
		if c == ',' || c == ' ' {
			break
		}

		if c < '0' || c > '9' {
			return 0
		}

		n += int(c - '0')
		digits++
	}

	if n > 100 || digits > 3 {
		return 0
	}

	return n
}

var gzipWriters = sync.Pool{
	New: func() any {
		zw, _ := gzip.NewWriterLevel(io.Discard, gzipLevel) // the level is valid

		return zw
	},
}

// writeGzip answers status with the body of f compressed. The length is not
// known up front: there is no Content-Length and no Accept-Ranges (a range of
// a compressed body is not a range of the file, so ranges are ignored).
func writeGzip(w http.ResponseWriter, r *http.Request, f io.Reader, status int) {
	h := w.Header()
	h.Set("Content-Encoding", "gzip")
	h.Del("Content-Length")
	h.Del("Accept-Ranges")
	w.WriteHeader(status)

	if r.Method == http.MethodHead {
		return
	}

	zw, ok := gzipWriters.Get().(*gzip.Writer)
	if !ok {
		return
	}
	defer gzipWriters.Put(zw)

	zw.Reset(w)

	if _, err := io.Copy(zw, f); err != nil {
		return
	}

	_ = zw.Close()
}
