package server

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// modTime is the modification time of every fixture file.
var modTime = time.Date(2026, 12, 17, 12, 29, 34, 0, time.UTC)

const (
	lastModified = "Thu, 17 Dec 2026 12:29:34 GMT"
	textHTML     = "text/html"
)

// page returns an HTML body of at least 256 bytes, so it is compressible.
func page(title string) string {
	return "<!doctype html><title>" + title + "</title>" + strings.Repeat("<p>lorem ipsum</p>", 20)
}

// fixture is a small site laid out like the real build.
var fixture = map[string]string{
	"index.html":                        page("home"),
	"erangel/index.html":                page("erangel"),
	"404.html":                          page("not found"),
	"robots.txt":                        "User-agent: *\nAllow: /\n",
	"llms.txt":                          strings.Repeat("llms ", 100),
	"sitemap.xml":                       "<urlset>" + strings.Repeat("<url></url>", 30) + "</urlset>",
	"favicon.svg":                       "<svg>" + strings.Repeat(" ", 300) + "</svg>",
	"manifest.webmanifest":              `{"name":"pubg-map"` + strings.Repeat(" ", 300) + "}",
	"sw.js":                             "self.x=1;" + strings.Repeat(" ", 300),
	"registerSW.js":                     "register();",
	"workbox-4e9e9954.js":               "workbox();" + strings.Repeat(" ", 300),
	"og/erangel.jpg":                    strings.Repeat("\xff\xd8jpeg", 100),
	"assets/index-abc.js":               "console.log(1);" + strings.Repeat(" ", 300),
	"assets/index-abc.css":              "body{}" + strings.Repeat(" ", 300),
	"assets/font-abc.woff2":             strings.Repeat("w2", 200),
	"assets/font-abc.woff":              strings.Repeat("w1", 200),
	"assets/tiles/erangel/info.json":    `{"width":8192,"height":8192,"version":"6ab4a113"}`,
	"assets/tiles/erangel/0/0/0.webp":   strings.Repeat("RIFFwebp", 100),
	"assets/tiles/erangel/5/31/31.webp": strings.Repeat("RIFFwebp", 10),
	"assets/data.bin":                   "binary",
	"nested/deeper/file.txt":            "nested",
	".env":                              "SECRET=1",
	"assets/.hidden.js":                 "hidden",
	"erangel/.git/config":               "[core]",
}

func newTestServer(t *testing.T, accessLog io.Writer) (*Server, string) {
	t.Helper()

	dir := t.TempDir()
	for name, body := range fixture {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}

		if err := os.Chtimes(p, modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}

	// a symlink that points out of the root must not be followed
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(outside, filepath.Join(dir, "leak.txt")); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(filepath.Dir(outside), filepath.Join(dir, "assets", "out")); err != nil {
		t.Fatal(err)
	}

	s, err := New(dir, accessLog)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { s.Close() })

	return s, dir
}

func do(t *testing.T, s http.Handler, method, target string, headers ...string) *http.Response {
	t.Helper()

	r := httptest.NewRequestWithContext(t.Context(), method, target, nil)

	for _, h := range headers {
		name, value, _ := strings.Cut(h, ": ")
		r.Header.Add(name, value)
	}

	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)

	return w.Result()
}

func body(t *testing.T, res *http.Response) string {
	t.Helper()

	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}

	if res.Header.Get("Content-Encoding") == "gzip" && len(b) > 0 {
		zr, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}

		if b, err = io.ReadAll(zr); err != nil {
			t.Fatal(err)
		}
	}

	return string(b)
}

func errorPage(status int) string {
	text := http.StatusText(status)

	code := strconv.Itoa(status)

	return "<html>\r\n<head><title>" + code + " " + text + "</title></head>\r\n<body>\r\n" +
		"<center><h1>" + code + " " + text + "</h1></center>\r\n</body>\r\n</html>\r\n"
}

// etagOf is nginx's ETag of a fixture file.
func etagOf(name string) string {
	return fmt.Sprintf(`"%x-%x"`, modTime.Unix(), len(fixture[name]))
}

func lenOf(name string) string {
	return strconv.Itoa(len(fixture[name]))
}

// absent marks a header that must not be in the answer.
const absent = "<absent>"

func checkHeaders(t *testing.T, res *http.Response, want map[string]string) {
	t.Helper()

	for name, v := range want {
		got, ok := res.Header[http.CanonicalHeaderKey(name)]
		switch {
		case v == absent && ok:
			t.Errorf("%s = %q, want none", name, got)
		case v != absent && (!ok || got[0] != v):
			t.Errorf("%s = %q, want %q", name, got, v)
		}
	}
}

func TestRoutes(t *testing.T) {
	t.Parallel()

	s, _ := newTestServer(t, nil)

	tests := []struct {
		name    string
		method  string
		target  string
		headers []string
		status  int
		want    map[string]string
		body    string // "" skips the check; "-" means empty
	}{
		{
			name: "healthz", target: "/healthz", status: http.StatusOK, body: "ok",
			want: map[string]string{"Content-Type": "text/plain", "Content-Length": "2", "Cache-Control": absent},
		},
		{name: "healthz HEAD", method: http.MethodHead, target: "/healthz", status: http.StatusOK, body: "-"},
		{name: "healthz with a query", target: "/healthz?x=1", status: http.StatusOK, body: "ok"},
		{
			name: "healthz/ is a page name", target: "/healthz/", status: http.StatusMovedPermanently,
			want: map[string]string{"Location": "/healthz"},
		},
		{
			name: "home", target: "/", status: http.StatusOK, body: fixture["index.html"],
			want: map[string]string{
				"Content-Type": textHTML, "Cache-Control": "no-cache", "Last-Modified": lastModified,
				"Vary": "Accept-Encoding", "Accept-Ranges": "bytes", "ETag": etagOf("index.html"),
				"Content-Length": lenOf("index.html"),
			},
		},
		{
			name: "map page from its index.html", target: "/erangel", status: http.StatusOK,
			body: fixture["erangel/index.html"], want: map[string]string{"Cache-Control": "no-cache"},
		},
		{
			name: "map page with a query", target: "/erangel?x=1", status: http.StatusOK,
			body: fixture["erangel/index.html"],
		},
		{
			name: "trailing slash redirects", target: "/erangel/", status: http.StatusMovedPermanently,
			body: errorPage(http.StatusMovedPermanently),
			want: map[string]string{"Location": "/erangel", "Cache-Control": absent, "Content-Type": textHTML},
		},
		{
			name: "trailing slash keeps the query", target: "/erangel/?a=1&b=%20", status: http.StatusMovedPermanently,
			want: map[string]string{"Location": "/erangel?a=1&b=%20"},
		},
		{
			name: "trailing slash on any page name", target: "/no-such-map-2/", status: http.StatusMovedPermanently,
			want: map[string]string{"Location": "/no-such-map-2"},
		},
		{
			name: "/index.html redirects to /", target: "/index.html", status: http.StatusMovedPermanently,
			want: map[string]string{"Location": "/", "Cache-Control": "no-cache"},
		},
		{
			name: "/index.html keeps the query", target: "/index.html?x=1", status: http.StatusMovedPermanently,
			want: map[string]string{"Location": "/?x=1"},
		},
		{
			name: "/<map>/index.html redirects", target: "/erangel/index.html?x", status: http.StatusMovedPermanently,
			want: map[string]string{"Location": "/erangel?x", "Cache-Control": "no-cache"},
		},
		{
			name: "/<name>/index.html redirects even when the page does not exist", target: "/foo/index.html",
			status: http.StatusMovedPermanently, want: map[string]string{"Location": "/foo"},
		},
		{
			name: "redirect HEAD has no body", method: http.MethodHead, target: "/erangel/",
			status: http.StatusMovedPermanently, body: "-",
			want: map[string]string{"Content-Length": strconv.Itoa(len(errorPage(http.StatusMovedPermanently)))},
		},
		{
			name: "encoded index.html is the file", target: "/%69ndex.html", status: http.StatusOK,
			body: fixture["index.html"], want: map[string]string{"Cache-Control": "no-cache"},
		},
		{
			name: "encoded slash before index.html is the file", target: "/erangel%2Findex.html", status: http.StatusOK,
			body: fixture["erangel/index.html"],
		},
		{
			name: "fragment is ignored", target: "/robots.txt#top", status: http.StatusOK, body: fixture["robots.txt"],
		},
		{
			name: "missing address is the 404 page", target: "/nope", status: http.StatusNotFound,
			body: fixture["404.html"],
			want: map[string]string{
				"Content-Type": textHTML, "Cache-Control": absent, "Last-Modified": absent,
				"ETag": etagOf("404.html"), "Vary": "Accept-Encoding", "Accept-Ranges": absent,
			},
		},
		{name: "404.html is not an address", target: "/404.html", status: http.StatusNotFound, body: fixture["404.html"]},
		{name: "404.html/ either", target: "/404.html/", status: http.StatusNotFound, body: fixture["404.html"]},
		{name: "a directory is not a page", target: "/og", status: http.StatusNotFound, body: fixture["404.html"]},
		{
			name: "nested directory with a slash", target: "/nested/deeper/", status: http.StatusNotFound,
			body: fixture["404.html"],
		},
		{name: "a file is not a directory", target: "/robots.txt/", status: http.StatusNotFound},
		{
			name: "missing asset is a plain 404", target: "/assets/index-old.js", status: http.StatusNotFound,
			body: errorPage(http.StatusNotFound),
			want: map[string]string{"Cache-Control": absent, "Vary": absent, "ETag": absent, "Content-Type": textHTML},
		},
		{
			name: "missing tile is a plain 404", target: "/assets/tiles/erangel/9/9/9.webp", status: http.StatusNotFound,
			body: errorPage(http.StatusNotFound), want: map[string]string{"Cache-Control": absent},
		},
		{name: "assets directory", target: "/assets/", status: http.StatusNotFound, body: errorPage(404)},
		{name: "tiles directory", target: "/assets/tiles/erangel", status: http.StatusNotFound, body: errorPage(404)},
		{name: "asset with a slash", target: "/assets/index-abc.js/", status: http.StatusNotFound, body: errorPage(404)},
		{name: "/assets/index.html redirects", target: "/assets/index.html", status: http.StatusMovedPermanently},
		{name: "/assets without slash", target: "/assets", status: http.StatusNotFound, body: fixture["404.html"]},
		{
			name: "tile", target: "/assets/tiles/erangel/0/0/0.webp", status: http.StatusOK,
			body: fixture["assets/tiles/erangel/0/0/0.webp"],
			want: map[string]string{"Content-Type": "image/webp", "Cache-Control": immutable, "Vary": absent},
		},
		{
			name: "manifest", target: "/manifest.webmanifest", status: http.StatusOK,
			want: map[string]string{"Content-Type": "application/manifest+json", "Cache-Control": "no-cache"},
		},
		{
			name: "unknown extension", target: "/assets/data.bin", status: http.StatusOK,
			want: map[string]string{"Content-Type": "application/octet-stream", "Cache-Control": absent},
		},
		{name: "small file is never compressed", target: "/robots.txt", status: http.StatusOK,
			headers: []string{"Accept-Encoding: gzip"},
			want:    map[string]string{"Content-Encoding": absent, "Vary": absent, "Content-Length": lenOf("robots.txt")}},
		// hostile paths
		{name: "double slash host", target: "//evil.com/", status: http.StatusNotFound, body: fixture["404.html"]},
		{name: "backslash host", target: `/\evil.com/`, status: http.StatusNotFound, want: map[string]string{"Location": absent}},
		{name: "encoded backslash host", target: "/%5Cevil.com/", status: http.StatusNotFound},
		{name: "encoded slash host", target: "/%2Fevil.com/", status: http.StatusNotFound},
		{name: "triple slash host", target: "///evil.com/", status: http.StatusNotFound},
		{name: "dot dot above the root", target: "/../etc/passwd", status: http.StatusBadRequest, body: errorPage(400)},
		{name: "encoded dot dot", target: "/%2e%2e/etc/passwd", status: http.StatusBadRequest},
		{name: "encoded slashes and dots", target: "/assets/..%2f..%2fetc/passwd", status: http.StatusBadRequest},
		{name: "upper-case encoded dots", target: "/%2E%2E/%2E%2E/etc/passwd", status: http.StatusBadRequest},
		{name: "dot dot inside the root", target: "/og/../robots.txt", status: http.StatusOK, body: fixture["robots.txt"]},
		{name: "dot segment", target: "/assets/./tiles/erangel/info.json", status: http.StatusOK},
		{name: "trailing dot", target: "/erangel/.", status: http.StatusMovedPermanently},
		{name: "trailing dot dot", target: "/erangel/..", status: http.StatusOK, body: fixture["index.html"]},
		{name: "double encoded dots", target: "/%252e%252e/robots.txt", status: http.StatusNotFound},
		{name: "overlong UTF-8 dots", target: "/%C0%AE%C0%AE/robots.txt", status: http.StatusNotFound},
		{name: "NUL byte", target: "/robots.txt%00.html", status: http.StatusBadRequest},
		{name: "NUL byte alone", target: "/%00", status: http.StatusBadRequest},
		{name: "dotfile", target: "/.env", status: http.StatusNotFound, body: fixture["404.html"]},
		{name: "dot directory", target: "/erangel/.git/config", status: http.StatusNotFound},
		{name: "dotfile in assets", target: "/assets/.hidden.js", status: http.StatusNotFound, body: errorPage(404)},
		{name: "symlink out of the root", target: "/leak.txt", status: http.StatusNotFound, body: fixture["404.html"]},
		{name: "symlinked directory out of the root", target: "/assets/out/secret.txt", status: http.StatusNotFound},
		{name: "long path", target: "/" + strings.Repeat("a", 5000), status: http.StatusNotFound},
		{name: "longest request line", target: "/" + strings.Repeat("a", 8176), status: http.StatusNotFound},
		{
			name: "request line too long", target: "/" + strings.Repeat("a", 8177),
			status: http.StatusRequestURITooLong, body: errorPage(http.StatusRequestURITooLong),
		},
		{name: "query too long", target: "/?" + strings.Repeat("q", 8176), status: http.StatusRequestURITooLong},
		// methods
		{
			name: "POST", method: http.MethodPost, target: "/", status: http.StatusMethodNotAllowed,
			body: errorPage(http.StatusMethodNotAllowed), want: map[string]string{"Allow": "GET, HEAD"},
		},
		{name: "POST healthz", method: http.MethodPost, target: "/healthz", status: http.StatusMethodNotAllowed},
		{name: "PUT redirect", method: http.MethodPut, target: "/erangel/", status: http.StatusMethodNotAllowed},
		{name: "DELETE missing", method: http.MethodDelete, target: "/nope", status: http.StatusMethodNotAllowed},
		{name: "OPTIONS", method: http.MethodOptions, target: "/", status: http.StatusMethodNotAllowed},
		{name: "TRACE", method: http.MethodTrace, target: "/", status: http.StatusMethodNotAllowed},
		{name: "PATCH", method: http.MethodPatch, target: "/robots.txt", status: http.StatusMethodNotAllowed},
		{name: "unknown method", method: "FOO", target: "/", status: http.StatusMethodNotAllowed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			method := tt.method
			if method == "" {
				method = http.MethodGet
			}

			res := do(t, s, method, tt.target, tt.headers...)
			if res.StatusCode != tt.status {
				t.Fatalf("status %d, want %d", res.StatusCode, tt.status)
			}

			checkHeaders(t, res, tt.want)

			got := body(t, res)

			switch tt.body {
			case "":
			case "-":
				if got != "" {
					t.Errorf("body %q, want none", got)
				}
			default:
				if got != tt.body {
					t.Errorf("body %q, want %q", got, tt.body)
				}
			}
		})
	}
}

// Every answer carries the security headers, errors and redirects included.
func TestSecurityHeadersOnEveryAnswer(t *testing.T) {
	t.Parallel()

	s, _ := newTestServer(t, nil)

	for _, rq := range []struct{ method, target string }{
		{http.MethodGet, "/"}, {http.MethodHead, "/"}, {http.MethodGet, "/healthz"}, {http.MethodGet, "/erangel/"},
		{http.MethodGet, "/index.html"}, {http.MethodGet, "/nope"}, {http.MethodGet, "/assets/nope.js"},
		{http.MethodGet, "/../x"}, {http.MethodGet, "/" + strings.Repeat("a", 9000)}, {http.MethodPost, "/"},
		{http.MethodGet, "/assets/tiles/erangel/0/0/0.webp"},
	} {
		res := do(t, s, rq.method, rq.target)
		checkHeaders(t, res, map[string]string{
			"X-Content-Type-Options":    "nosniff",
			"Strict-Transport-Security": "max-age=31536000",
			"Referrer-Policy":           "strict-origin-when-cross-origin",
		})
	}

	for _, extra := range [][]string{
		{"If-None-Match: *"}, {`If-Match: "x"`}, {"Range: bytes=9999-"}, {"Range: bytes=0-1"}, {"Accept-Encoding: gzip"},
	} {
		res := do(t, s, http.MethodGet, "/", extra...)
		checkHeaders(t, res, map[string]string{"X-Content-Type-Options": "nosniff"})
	}
}

func TestCacheControl(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"/assets/tiles/erangel/0/0/0.webp":  immutable,
		"/assets/tiles/erangel/info.json":   "public, max-age=3600",
		"/assets/tiles/info.json":           "", // info.json lives in a map directory
		"/assets/index-abc.js":              immutable,
		"/assets/index-abc.css":             immutable,
		"/assets/font.woff2":                immutable,
		"/assets/font.woff":                 immutable,
		"/assets/tiles/erangel/x.js":        immutable,
		"/assets/data.bin":                  "",
		"/workbox-4e9e9954.js":              immutable,
		"/sw.js":                            noCache,
		"/registerSW.js":                    noCache,
		"/manifest.webmanifest":             noCache,
		"/index.html":                       noCache,
		"/erangel/index.html":               noCache,
		"/og/erangel.jpg":                   "public, max-age=86400",
		"/og/erangel.png":                   "",
		"/robots.txt":                       "",
		"/sitemap.xml":                      "",
		"/favicon.svg":                      "",
		"/llms.txt":                         "",
		"/404.html":                         "",
		"/sw.js.map":                        "",
		"/assets/tiles/erangel/0/0/0.webpx": "",
	}

	for p, want := range tests {
		if got := cacheControl(p); got != want {
			t.Errorf("cacheControl(%q) = %q, want %q", p, got, want)
		}
	}
}

// Cache-Control goes on successful answers only, never on an error.
func TestCacheControlOnlyOnSuccess(t *testing.T) {
	t.Parallel()

	s, _ := newTestServer(t, nil)

	tests := []struct {
		target  string
		headers []string
		status  int
		want    string
	}{
		{"/assets/tiles/erangel/0/0/0.webp", nil, http.StatusOK, immutable},
		{"/assets/tiles/erangel/0/0/0.webp", []string{"Range: bytes=0-1"}, http.StatusPartialContent, immutable},
		{"/assets/tiles/erangel/0/0/0.webp", []string{"If-Modified-Since: " + lastModified}, http.StatusNotModified, immutable},
		// nginx added Cache-Control before its range filter turned the answer into a 416
		{"/assets/tiles/erangel/0/0/0.webp", []string{"Range: bytes=9999-"}, http.StatusRequestedRangeNotSatisfiable, immutable},
		{"/assets/tiles/erangel/0/0/0.webp", []string{`If-Match: "x"`}, http.StatusPreconditionFailed, absent},
		{"/assets/tiles/erangel/9/9/9.webp", nil, http.StatusNotFound, absent},
		{"/assets/index-old.js", nil, http.StatusNotFound, absent},
		{"/nope.js", nil, http.StatusNotFound, absent},
		{"/sw.js", nil, http.StatusOK, noCache},
	}

	for _, tt := range tests {
		res := do(t, s, http.MethodGet, tt.target, tt.headers...)
		if res.StatusCode != tt.status {
			t.Errorf("%s %v: status %d, want %d", tt.target, tt.headers, res.StatusCode, tt.status)
		}

		checkHeaders(t, res, map[string]string{"Cache-Control": tt.want})
	}
}

func TestContentType(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"/index.html":            textHTML,
		"/a.css":                 "text/css",
		"/a.js":                  "application/javascript",
		"/a.json":                "application/json",
		"/manifest.webmanifest":  "application/manifest+json",
		"/robots.txt":            "text/plain",
		"/sitemap.xml":           "text/xml",
		"/favicon.svg":           "image/svg+xml",
		"/a.webp":                "image/webp",
		"/a.jpg":                 "image/jpeg",
		"/a.JPG":                 "image/jpeg",
		"/a.png":                 "image/png",
		"/a.woff":                "font/woff",
		"/a.woff2":               "font/woff2",
		"/a.map":                 "application/octet-stream",
		"/noext":                 "application/octet-stream",
		"/assets/tiles/a/b.webp": "image/webp",
	}

	for p, want := range tests {
		if got := contentType(p); got != want {
			t.Errorf("contentType(%q) = %q, want %q", p, got, want)
		}
	}
}

func TestNormalize(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   string
		want string
		ok   bool
	}{
		{"/", "/", true},
		{"/erangel", "/erangel", true},
		{"/erangel/", "/erangel/", true},
		{"//evil.com/", "/evil.com/", true},
		{"///a//b///", "/a/b/", true},
		{"/a/./b", "/a/b", true},
		{"/a/.", "/a/", true},
		{"/a/..", "/", true},
		{"/a/../", "/", true},
		{"/a/b/../c", "/a/c", true},
		{"/.", "/", true},
		{"/./", "/", true},
		{"/..", "", false},
		{"/../a", "", false},
		{"/a/../../b", "", false},
		{"/a\x00b", "", false},
		{"a", "", false},
		{"", "", false},
		{"/...", "/...", true},
		{"/.env", "/.env", true},
	}

	for _, tt := range tests {
		got, ok := normalize(tt.in)
		if got != tt.want || ok != tt.ok {
			t.Errorf("normalize(%q) = %q, %v; want %q, %v", tt.in, got, ok, tt.want, tt.ok)
		}
	}
}

func TestGzip(t *testing.T) {
	t.Parallel()

	s, _ := newTestServer(t, nil)

	tests := []struct {
		name    string
		method  string
		target  string
		headers []string
		gzipped bool
		vary    bool
	}{
		{"page", http.MethodGet, "/", []string{"Accept-Encoding: gzip"}, true, true},
		{"page without Accept-Encoding", http.MethodGet, "/", nil, false, true},
		{"page HEAD", http.MethodHead, "/", []string{"Accept-Encoding: gzip"}, true, true},
		{"404 page", http.MethodGet, "/nope", []string{"Accept-Encoding: gzip"}, true, true},
		{"script", http.MethodGet, "/assets/index-abc.js", []string{"Accept-Encoding: deflate, gzip"}, true, true},
		{"stylesheet", http.MethodGet, "/assets/index-abc.css", []string{"Accept-Encoding: gzip"}, true, true},
		{"manifest", http.MethodGet, "/manifest.webmanifest", []string{"Accept-Encoding: gzip"}, true, true},
		{"svg", http.MethodGet, "/favicon.svg", []string{"Accept-Encoding: gzip"}, true, true},
		{"xml", http.MethodGet, "/sitemap.xml", []string{"Accept-Encoding: gzip"}, true, true},
		{"text", http.MethodGet, "/llms.txt", []string{"Accept-Encoding: gzip"}, true, true},
		{"webp never", http.MethodGet, "/assets/tiles/erangel/0/0/0.webp", []string{"Accept-Encoding: gzip"}, false, false},
		{"jpeg never", http.MethodGet, "/og/erangel.jpg", []string{"Accept-Encoding: gzip"}, false, false},
		{"woff2 never", http.MethodGet, "/assets/font-abc.woff2", []string{"Accept-Encoding: gzip"}, false, false},
		{"small file", http.MethodGet, "/robots.txt", []string{"Accept-Encoding: gzip"}, false, false},
		{"small json", http.MethodGet, "/assets/tiles/erangel/info.json", []string{"Accept-Encoding: gzip"}, false, false},
		{"q=0", http.MethodGet, "/", []string{"Accept-Encoding: gzip;q=0"}, false, true},
		{"upper case", http.MethodGet, "/", []string{"Accept-Encoding: GZIP"}, true, true},
		{"through a proxy", http.MethodGet, "/", []string{"Accept-Encoding: gzip", "Via: 1.1 proxy"}, false, true},
		{"range ignored", http.MethodGet, "/", []string{"Accept-Encoding: gzip", "Range: bytes=0-9"}, true, true},
		{"redirect", http.MethodGet, "/erangel/", []string{"Accept-Encoding: gzip"}, false, false},
		{"plain 404", http.MethodGet, "/assets/x.js", []string{"Accept-Encoding: gzip"}, false, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res := do(t, s, tt.method, tt.target, tt.headers...)

			if got := res.Header.Get("Content-Encoding") == "gzip"; got != tt.gzipped {
				t.Fatalf("gzipped = %v, want %v", got, tt.gzipped)
			}

			if got := res.Header.Get("Vary") == "Accept-Encoding"; got != tt.vary {
				t.Errorf("Vary = %q, want it: %v", res.Header.Get("Vary"), tt.vary)
			}

			if !tt.gzipped {
				return
			}

			checkHeaders(t, res, map[string]string{"Content-Length": absent, "Accept-Ranges": absent})

			if etag := res.Header.Get("ETag"); !strings.HasPrefix(etag, `W/"`) {
				t.Errorf("ETag %q is not weak", etag)
			}

			got := body(t, res)
			if tt.method == http.MethodHead {
				if got != "" {
					t.Errorf("HEAD has a body")
				}

				return
			}

			name := strings.TrimPrefix(tt.target, "/")
			if name == "" {
				name = "index.html"
			} else if _, ok := fixture[name]; !ok {
				name = "404.html"
			}

			if got != fixture[name] {
				t.Errorf("decompressed body differs from %s", name)
			}
		})
	}
}

func TestHTTP10IsNotCompressed(t *testing.T) {
	t.Parallel()

	s, _ := newTestServer(t, nil)

	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	r.Proto, r.ProtoMajor, r.ProtoMinor = "HTTP/1.0", 1, 0
	r.Header.Set("Accept-Encoding", "gzip")

	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)

	if w.Header().Get("Content-Encoding") != "" {
		t.Error("HTTP/1.0 answer is compressed")
	}
}

func TestAcceptEncoding(t *testing.T) {
	t.Parallel()

	tests := map[string]bool{
		"gzip":                true,
		"gzip, deflate, br":   true,
		"deflate, gzip":       true,
		"deflate,gzip":        true,
		"GZIP":                true,
		"gzip;q=1":            true,
		"gzip; q=1":           true,
		"gzip;q=0.5":          true,
		"gzip;q=0.001":        true,
		"gzip;q=1.0":          true,
		"gzip;q=0":            false,
		"gzip;q=0.0":          false,
		"gzip;q=0.000":        false,
		"gzip;q=1.5":          false,
		"gzip;q=0.0001":       false,
		"gzip;q=":             false,
		"gzip;level=1":        false,
		"gzip;q=0, deflate":   false,
		"identity, gzip;q=0":  false,
		"gzip;q=0.5, deflate": true,
		"gzipx":               false,
		"x-gzip":              false,
		"nogzip":              false,
		"nogzip, gzip":        true,
		"br":                  false,
		"*":                   false,
		"":                    false,
		" gzip":               true,
		"gzip ":               true,
		"gzip ,br":            true,
	}

	for ae, want := range tests {
		if got := acceptEncodingHasGzip(ae); got != want {
			t.Errorf("acceptEncodingHasGzip(%q) = %v, want %v", ae, got, want)
		}
	}
}

func TestConditionalRequests(t *testing.T) {
	t.Parallel()

	s, _ := newTestServer(t, nil)

	etag := etagOf("index.html")

	later := modTime.Add(time.Second).Format(http.TimeFormat)
	earlier := modTime.Add(-time.Hour).Format(http.TimeFormat)

	tests := []struct {
		name    string
		target  string
		headers []string
		status  int
	}{
		{"If-Modified-Since exact", "/", []string{"If-Modified-Since: " + lastModified}, http.StatusNotModified},
		{"If-Modified-Since later is not exact", "/", []string{"If-Modified-Since: " + later}, http.StatusOK},
		{"If-Modified-Since earlier", "/", []string{"If-Modified-Since: " + earlier}, http.StatusOK},
		{"If-Modified-Since garbage", "/", []string{"If-Modified-Since: garbage"}, http.StatusOK},
		{"If-None-Match", "/", []string{"If-None-Match: " + etag}, http.StatusNotModified},
		{"If-None-Match weak", "/", []string{"If-None-Match: W/" + etag}, http.StatusNotModified},
		{"If-None-Match in a list", "/", []string{`If-None-Match: "a", ` + etag + ` , "b"`}, http.StatusNotModified},
		{"If-None-Match star", "/", []string{"If-None-Match: *"}, http.StatusNotModified},
		{"If-None-Match other", "/", []string{`If-None-Match: "other"`}, http.StatusOK},
		{"If-None-Match prefix only", "/", []string{`If-None-Match: "6b23d5ae-15e`}, http.StatusOK},
		{
			"both must match", "/", []string{`If-None-Match: "other"`, "If-Modified-Since: " + lastModified},
			http.StatusOK,
		},
		{
			"both must match, date", "/", []string{"If-None-Match: " + etag, "If-Modified-Since: " + later},
			http.StatusOK,
		},
		{"both match", "/", []string{"If-None-Match: " + etag, "If-Modified-Since: " + lastModified}, http.StatusNotModified},
		{"If-Match other", "/", []string{`If-Match: "other"`}, http.StatusPreconditionFailed},
		{"If-Match weak is not strong", "/", []string{"If-Match: W/" + etag}, http.StatusPreconditionFailed},
		{"If-Match", "/", []string{"If-Match: " + etag}, http.StatusOK},
		{"If-Match star", "/", []string{"If-Match: *"}, http.StatusOK},
		{"If-Unmodified-Since earlier", "/", []string{"If-Unmodified-Since: " + earlier}, http.StatusPreconditionFailed},
		{"If-Unmodified-Since exact", "/", []string{"If-Unmodified-Since: " + lastModified}, http.StatusOK},
		{"If-Unmodified-Since garbage", "/", []string{"If-Unmodified-Since: garbage"}, http.StatusPreconditionFailed},
		{"404 page is never 304", "/nope", []string{"If-None-Match: *"}, http.StatusNotFound},
		{"redirect is never 304", "/erangel/", []string{"If-None-Match: *"}, http.StatusMovedPermanently},
		{"304 before ranges", "/", []string{"If-None-Match: " + etag, "Range: bytes=0-1"}, http.StatusNotModified},
		{"304 before compression", "/", []string{"If-None-Match: " + etag, "Accept-Encoding: gzip"}, http.StatusNotModified},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res := do(t, s, http.MethodGet, tt.target, tt.headers...)
			if res.StatusCode != tt.status {
				t.Fatalf("status %d, want %d", res.StatusCode, tt.status)
			}

			switch tt.status {
			case http.StatusNotModified:
				checkHeaders(t, res, map[string]string{
					"ETag": etag, "Last-Modified": lastModified, "Cache-Control": "no-cache",
					"Content-Type": absent, "Content-Length": absent, "Vary": absent, "Content-Encoding": absent,
				})

				if b := body(t, res); b != "" {
					t.Errorf("304 with a body")
				}
			case http.StatusPreconditionFailed:
				checkHeaders(t, res, map[string]string{
					"ETag": absent, "Last-Modified": absent, "Cache-Control": absent, "Content-Type": textHTML,
				})
			}
		})
	}
}

func TestRanges(t *testing.T) {
	t.Parallel()

	s, _ := newTestServer(t, nil)

	const robots = "/robots.txt"

	etag := etagOf("robots.txt")
	full := fixture["robots.txt"]
	size := lenOf("robots.txt")

	tests := []struct {
		name    string
		method  string
		target  string
		headers []string
		status  int
		body    string
		want    map[string]string
	}{
		{
			name: "first bytes", target: robots, headers: []string{"Range: bytes=0-9"},
			status: http.StatusPartialContent, body: full[:10],
			want: map[string]string{
				"Content-Range": "bytes 0-9/" + size, "Content-Length": "10", "Content-Type": "text/plain",
				"Accept-Ranges": absent, "ETag": etag, "Last-Modified": lastModified,
			},
		},
		{name: "suffix", target: robots, headers: []string{"Range: bytes=-5"}, status: http.StatusPartialContent, body: full[len(full)-5:]},
		{name: "open end", target: robots, headers: []string{"Range: bytes=20-"}, status: http.StatusPartialContent, body: full[20:]},
		{
			name: "end past the file is clipped", target: robots, headers: []string{"Range: bytes=10-999"},
			status: http.StatusPartialContent, body: full[10:], want: map[string]string{"Content-Range": "bytes 10-" + strconv.Itoa(len(full)-1) + "/" + size},
		},
		{name: "suffix longer than the file", target: robots, headers: []string{"Range: bytes=-999"}, status: http.StatusPartialContent, body: full},
		{name: "unit in capitals", target: robots, headers: []string{"Range: BYTES=0-1"}, status: http.StatusPartialContent, body: full[:2]},
		{name: "spaces", target: robots, headers: []string{"Range: bytes= 0 - 1"}, status: http.StatusPartialContent, body: full[:2]},
		{
			name: "HEAD", method: http.MethodHead, target: robots, headers: []string{"Range: bytes=0-9"},
			status: http.StatusPartialContent, body: "", want: map[string]string{"Content-Length": "10"},
		},
		{
			name: "two ranges", target: robots, headers: []string{"Range: bytes=0-1,5-6"},
			status: http.StatusPartialContent,
			body: "\r\n--B\r\nContent-Type: text/plain\r\nContent-Range: bytes 0-1/" + size + "\r\n\r\nUs" +
				"\r\n--B\r\nContent-Type: text/plain\r\nContent-Range: bytes 5-6/" + size + "\r\n\r\nag\r\n--B--\r\n",
		},
		{name: "unknown unit", target: robots, headers: []string{"Range: items=0-1"}, status: http.StatusOK, body: full,
			want: map[string]string{"Accept-Ranges": "bytes"}},
		{name: "ranges larger than the file", target: robots, headers: []string{"Range: bytes=0-20,0-20"}, status: http.StatusOK, body: full},
		{name: "-0", target: robots, headers: []string{"Range: bytes=-0"}, status: http.StatusRequestedRangeNotSatisfiable},
		{
			name: "start past the end", target: robots, headers: []string{"Range: bytes=24-"},
			status: http.StatusRequestedRangeNotSatisfiable, body: errorPage(http.StatusRequestedRangeNotSatisfiable),
			want: map[string]string{
				"Content-Range": "bytes */" + size, "Content-Type": textHTML, "ETag": absent, "Last-Modified": absent,
			},
		},
		{name: "syntax error", target: robots, headers: []string{"Range: bytes=abc"}, status: http.StatusRequestedRangeNotSatisfiable},
		{name: "reversed", target: robots, headers: []string{"Range: bytes=5-2"}, status: http.StatusRequestedRangeNotSatisfiable},
		{name: "trailing junk", target: robots, headers: []string{"Range: bytes=0-1 x"}, status: http.StatusRequestedRangeNotSatisfiable},
		{name: "empty item", target: robots, headers: []string{"Range: bytes=,0-1"}, status: http.StatusRequestedRangeNotSatisfiable},
		{name: "overflow", target: robots, headers: []string{"Range: bytes=99999999999999999999-"}, status: http.StatusRequestedRangeNotSatisfiable},
		{
			name: "one satisfiable", target: robots, headers: []string{"Range: bytes=0-1,99-"},
			status: http.StatusPartialContent, body: full[:2],
		},
		{name: "If-Range ETag", target: robots, headers: []string{"Range: bytes=0-1", "If-Range: " + etag}, status: http.StatusPartialContent},
		{name: "If-Range other ETag", target: robots, headers: []string{"Range: bytes=0-1", `If-Range: "x"`}, status: http.StatusOK, body: full},
		{name: "If-Range weak", target: robots, headers: []string{"Range: bytes=0-1", "If-Range: W/" + etag}, status: http.StatusOK},
		{name: "If-Range date", target: robots, headers: []string{"Range: bytes=0-1", "If-Range: " + lastModified}, status: http.StatusPartialContent},
		{name: "If-Range other date", target: robots, headers: []string{"Range: bytes=0-1", "If-Range: Mon, 01 Jan 2024 00:00:00 GMT"}, status: http.StatusOK},
		{name: "not on the 404 page", target: "/nope", headers: []string{"Range: bytes=0-1"}, status: http.StatusNotFound},
		{
			name: "416 keeps Cache-Control and Vary", target: "/", headers: []string{"Range: bytes=9999-"},
			status: http.StatusRequestedRangeNotSatisfiable,
			want:   map[string]string{"Cache-Control": "no-cache", "Vary": "Accept-Encoding"},
		},
		{
			name: "206 keeps Vary", target: "/", headers: []string{"Range: bytes=0-1"},
			status: http.StatusPartialContent, want: map[string]string{"Vary": "Accept-Encoding", "Cache-Control": "no-cache"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			method := tt.method
			if method == "" {
				method = http.MethodGet
			}

			res := do(t, s, method, tt.target, tt.headers...)
			if res.StatusCode != tt.status {
				t.Fatalf("status %d, want %d", res.StatusCode, tt.status)
			}

			checkHeaders(t, res, tt.want)

			got := body(t, res)
			if cl := res.Header.Get("Content-Length"); method == http.MethodGet && cl != strconv.Itoa(len(got)) {
				t.Errorf("Content-Length %s, body of %d bytes", cl, len(got))
			}

			if ct := res.Header.Get("Content-Type"); strings.HasPrefix(ct, "multipart/byteranges; boundary=") {
				b := strings.TrimPrefix(ct, "multipart/byteranges; boundary=")
				if len(b) != 20 {
					t.Errorf("boundary %q", b)
				}

				got = strings.ReplaceAll(got, b, "B")
			}

			if tt.body != "" && got != tt.body {
				t.Errorf("body %q, want %q", got, tt.body)
			}
		})
	}
}

func TestMatchETag(t *testing.T) {
	t.Parallel()

	const etag = `"abc-1"`

	tests := []struct {
		list       string
		weak, want bool
	}{
		{`"abc-1"`, false, true},
		{`"abc-1"`, true, true},
		{`W/"abc-1"`, true, true},
		{`W/"abc-1"`, false, false},
		{`"x", "abc-1"`, false, true},
		{`"x","abc-1"`, false, true},
		{`"x" ,	"abc-1"	`, false, true},
		{`"abc-1" x`, false, false},
		{`"abc-12"`, false, false},
		{`"abc-`, false, false},
		{`*`, false, true},
		{` *`, false, false},
		{``, false, false},
		{`"x"`, false, false},
	}

	for _, tt := range tests {
		if got := matchETag(tt.list, etag, tt.weak); got != tt.want {
			t.Errorf("matchETag(%q, weak=%v) = %v, want %v", tt.list, tt.weak, got, tt.want)
		}
	}
}

func TestParseRangeSpec(t *testing.T) {
	t.Parallel()

	tests := []struct {
		spec    string
		size    int64
		ranges  []byteRange
		outcome rangeOutcome
	}{
		{"0-9", 100, []byteRange{{0, 10}}, rangeOK},
		{"90-", 100, []byteRange{{90, 100}}, rangeOK},
		{"-10", 100, []byteRange{{90, 100}}, rangeOK},
		{"0-0", 100, []byteRange{{0, 1}}, rangeOK},
		{"0-1,5-6", 100, []byteRange{{0, 2}, {5, 7}}, rangeOK},
		{"5-6,0-1", 100, []byteRange{{5, 7}, {0, 2}}, rangeOK},
		{"0-200", 100, []byteRange{{0, 100}}, rangeOK},
		{"100-", 100, nil, rangeUnsatisfiable},
		{"-0", 100, nil, rangeUnsatisfiable},
		{"0-", 0, nil, rangeNone},
		{"0-60,0-60", 100, nil, rangeNone},
		{"x", 100, nil, rangeUnsatisfiable},
		{"1-0", 100, nil, rangeUnsatisfiable},
		{"0-1,", 100, nil, rangeUnsatisfiable},
		{"--1", 100, nil, rangeUnsatisfiable},
		{"9223372036854775807-", 100, nil, rangeUnsatisfiable},
		{"9223372036854775808-", 100, nil, rangeUnsatisfiable},
		{"0-9223372036854775807", 100, []byteRange{{0, 100}}, rangeOK},
	}

	for _, tt := range tests {
		ranges, outcome := parseRangeSpec(tt.spec, tt.size)
		if outcome != tt.outcome || len(ranges) != len(tt.ranges) {
			t.Errorf("parseRangeSpec(%q, %d) = %v, %v; want %v, %v", tt.spec, tt.size, ranges, outcome, tt.ranges, tt.outcome)

			continue
		}

		for i := range ranges {
			if ranges[i] != tt.ranges[i] {
				t.Errorf("parseRangeSpec(%q, %d) = %v; want %v", tt.spec, tt.size, ranges, tt.ranges)
			}
		}
	}
}

func TestAccessLog(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer

	s, _ := newTestServer(t, &buf)
	s.now = func() time.Time { return time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC) }

	for _, rq := range []struct {
		method, target string
		headers        []string
	}{
		{http.MethodGet, "/healthz", nil},
		{http.MethodPost, "/healthz", nil},
		{http.MethodGet, "/assets/tiles/erangel/0/0/0.webp", nil},
		{http.MethodGet, "/assets/tiles/erangel/9/9/9.webp", nil},
		{http.MethodGet, "/robots.txt", []string{"Referer: https://x/", "User-Agent: a \"quoted\"\nagent", "X-Forwarded-For: 1.2.3.4"}},
		{http.MethodHead, "/nope", nil},
		{http.MethodGet, "/erangel/?q=1", nil},
	} {
		do(t, s, rq.method, rq.target, rq.headers...)
	}

	want := `192.0.2.1 - - [17/Dec/2026:12:00:00 +0000] "GET /robots.txt HTTP/1.1" 200 23 "https://x/" "a \x22quoted\x22\x0Aagent" "1.2.3.4"
192.0.2.1 - - [17/Dec/2026:12:00:00 +0000] "HEAD /nope HTTP/1.1" 404 0 "-" "-" "-"
192.0.2.1 - - [17/Dec/2026:12:00:00 +0000] "GET /erangel/?q=1 HTTP/1.1" 301 134 "-" "-" "-"
`
	if got := buf.String(); got != want {
		t.Errorf("access log:\n%s\nwant:\n%s", got, want)
	}
}

// Addresses are case-sensitive, as on the image's file system.
func TestCaseSensitive(t *testing.T) {
	t.Parallel()

	s, dir := newTestServer(t, nil)
	if _, err := os.Stat(filepath.Join(dir, "INDEX.HTML")); err == nil {
		t.Skip("case-insensitive file system")
	}

	for _, target := range []string{"/Erangel", "/ERANGEL/", "/Robots.txt"} {
		if res := do(t, s, http.MethodGet, target); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", target, res.StatusCode)
		}
	}
}

func TestNewMissingRoot(t *testing.T) {
	t.Parallel()

	if _, err := New(filepath.Join(t.TempDir(), "nope"), nil); err == nil {
		t.Error("New on a missing directory succeeded")
	}
}

func TestMissing404PageFallsBack(t *testing.T) {
	t.Parallel()

	s, dir := newTestServer(t, nil)
	if err := os.Remove(filepath.Join(dir, "404.html")); err != nil {
		t.Fatal(err)
	}

	res := do(t, s, http.MethodGet, "/nope")
	if res.StatusCode != http.StatusNotFound || body(t, res) != errorPage(http.StatusNotFound) {
		t.Errorf("status %d", res.StatusCode)
	}
}

// Over a real connection: HEAD carries no body, and a compressed answer is
// streamed without Content-Length.
func TestOverTheWire(t *testing.T) {
	t.Parallel()

	s, _ := newTestServer(t, nil)
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)

	tr := &http.Transport{DisableCompression: true}
	t.Cleanup(tr.CloseIdleConnections)

	client := &http.Client{
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	for _, tt := range []struct {
		method, target, ae string
		status             int
		length             int64
	}{
		{http.MethodGet, "/", "", http.StatusOK, int64(len(fixture["index.html"]))},
		{http.MethodHead, "/", "", http.StatusOK, int64(len(fixture["index.html"]))},
		{http.MethodHead, "/", "gzip", http.StatusOK, -1},
		{http.MethodHead, "/nope", "", http.StatusNotFound, int64(len(fixture["404.html"]))},
		{http.MethodGet, "/erangel/", "", http.StatusMovedPermanently, 134},
	} {
		req, err := http.NewRequestWithContext(t.Context(), tt.method, srv.URL+tt.target, nil)
		if err != nil {
			t.Fatal(err)
		}

		if tt.ae != "" {
			req.Header.Set("Accept-Encoding", tt.ae)
		}

		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}

		b, _ := io.ReadAll(res.Body)
		res.Body.Close()

		if res.StatusCode != tt.status || res.ContentLength != tt.length {
			t.Errorf("%s %s (%s): %d, length %d; want %d, %d", tt.method, tt.target, tt.ae,
				res.StatusCode, res.ContentLength, tt.status, tt.length)
		}

		if tt.method == http.MethodHead && len(b) > 0 {
			t.Errorf("%s %s: body on HEAD", tt.method, tt.target)
		}
	}
}
