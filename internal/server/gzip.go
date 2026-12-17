package server

import (
	"compress/gzip"
	"io"
	"net/http"
	"strconv"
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

// acceptEncodingHasGzip reports whether the Accept-Encoding list names gzip
// (in any letter case) without refusing it with q=0.
func acceptEncodingHasGzip(ae string) bool {
	for item := range strings.SplitSeq(ae, ",") {
		name, params, _ := strings.Cut(item, ";")
		if strings.EqualFold(strings.TrimSpace(name), "gzip") {
			return !refused(params)
		}
	}

	return false
}

// refused reports whether the parameters of a coding carry a q-value of zero.
func refused(params string) bool {
	for param := range strings.SplitSeq(params, ";") {
		key, value, _ := strings.Cut(param, "=")
		if strings.EqualFold(strings.TrimSpace(key), "q") {
			q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)

			return err == nil && q == 0
		}
	}

	return false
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
