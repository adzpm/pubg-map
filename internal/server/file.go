package server

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"
)

// serveFile answers with the file f, found at the path p, in the order nginx's
// static module and its filters had: preconditions (412, 304), then
// Cache-Control, then compression, then ranges.
func serveFile(w http.ResponseWriter, r *http.Request, f *os.File, p string) {
	info, err := f.Stat()
	if err != nil {
		writeError(w, r, http.StatusInternalServerError)

		return
	}

	v := validatorsOf(info)
	h := w.Header()

	switch preconditions(r, v) {
	case preconditionFailed:
		writeError(w, r, http.StatusPreconditionFailed)

		return
	case notModified:
		writeNotModified(w, v, p)

		return
	case proceed:
	}

	ctype := contentType(p)
	if cc := cacheControl(p); cc != "" {
		h.Set("Cache-Control", cc)
	}

	if compressible(ctype, v.size) {
		h.Set("Vary", "Accept-Encoding")

		if acceptsGzip(r) {
			h.Set("Content-Type", ctype)
			h.Set("Last-Modified", v.lastModified())
			// the compressed body is not the file the strong ETag names
			h.Set("ETag", "W/"+v.etag)
			writeGzip(w, r, f, http.StatusOK)

			return
		}
	}

	serveUncompressed(w, r, f, ctype, v)
}

// serveUncompressed answers with the file as it is, a range of it (206) or 416,
// through net/http's ServeContent. The preconditions are settled already, so
// it only sees Range and If-Range. It answers a Range of more than 200 parts,
// or parts that add up to more than the file, with the whole file: what one
// request costs stays bounded, whatever its Range header holds. A whole file
// goes out with sendfile (recorder.ReadFrom).
func serveUncompressed(w http.ResponseWriter, r *http.Request, f *os.File, ctype string, v validators) {
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("ETag", v.etag)

	http.ServeContent(w, withoutPreconditions(r), "", time.Unix(v.modified, 0), f)
}

// preconditionHeaders are evaluated by preconditions, the same way for the
// compressed and the uncompressed answer (net/http's 304 would drop
// Last-Modified, which nginx sent and browsers keep).
var preconditionHeaders = []string{"If-Match", "If-Unmodified-Since", "If-None-Match", "If-Modified-Since"}

func withoutPreconditions(r *http.Request) *http.Request {
	clone := r

	for _, name := range preconditionHeaders {
		if _, ok := r.Header[name]; !ok {
			continue
		}

		if clone == r {
			clone = new(http.Request)
			*clone = *r
			clone.Header = r.Header.Clone()
		}

		clone.Header.Del(name)
	}

	return clone
}

// writeNotModified answers 304 with the validators and the Cache-Control of
// the file, and nothing that describes a body.
func writeNotModified(w http.ResponseWriter, v validators, p string) {
	h := w.Header()
	h.Set("Last-Modified", v.lastModified())
	h.Set("ETag", v.etag)

	if cc := cacheControl(p); cc != "" {
		h.Set("Cache-Control", cc)
	}

	w.WriteHeader(http.StatusNotModified)
}

// serveErrorPage answers status with the HTML file f as the body: no
// Last-Modified, no Cache-Control, no ranges or conditional answers, but an
// ETag and compression, as nginx answered its error_page.
func serveErrorPage(w http.ResponseWriter, r *http.Request, f *os.File, status int) {
	info, err := f.Stat()
	if err != nil {
		writeError(w, r, http.StatusInternalServerError)

		return
	}

	v := validatorsOf(info)
	h := w.Header()
	h.Set("Content-Type", "text/html")

	if compressible("text/html", v.size) {
		h.Set("Vary", "Accept-Encoding")

		if acceptsGzip(r) {
			h.Set("ETag", "W/"+v.etag)
			writeGzip(w, r, f, status)

			return
		}
	}

	h.Set("Content-Length", strconv.FormatInt(v.size, 10))
	h.Set("ETag", v.etag)
	w.WriteHeader(status)

	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, f)
	}
}

// validators are what conditional and range requests compare against: the
// modification time in whole seconds and nginx's ETag, "<mtime hex>-<size hex>".
type validators struct {
	modified int64
	size     int64
	etag     string
}

func validatorsOf(info os.FileInfo) validators {
	mod := info.ModTime().Unix()

	return validators{
		modified: mod,
		size:     info.Size(),
		etag:     fmt.Sprintf(`"%x-%x"`, mod, info.Size()),
	}
}

func (v validators) lastModified() string {
	return time.Unix(v.modified, 0).UTC().Format(http.TimeFormat)
}

// writeError answers status with a short HTML page, like nginx's built-in error
// pages (without its signature line). It also serves the bodies of redirects.
func writeError(w http.ResponseWriter, r *http.Request, status int) {
	text := http.StatusText(status)
	body := fmt.Sprintf("<html>\r\n<head><title>%d %s</title></head>\r\n<body>\r\n"+
		"<center><h1>%d %s</h1></center>\r\n</body>\r\n</html>\r\n", status, text, status, text)

	h := w.Header()
	h.Set("Content-Type", "text/html")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)

	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, body)
	}
}
