// Package server serves the built site: the prerendered pages, the hashed build
// assets and the tile pyramid. It holds every rule the nginx config of the
// previous image held (addresses, redirects, statuses, headers, cache policy,
// compression) and answers like it wherever a browser, a crawler or a cache
// can tell; where it deliberately differs, the comment next to the rule says
// why, and scripts/parity checks the rest against the last nginx image.
package server

import (
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// Server is the http.Handler of the site.
type Server struct {
	root *os.Root
	log  *accessLog
	now  func() time.Time
}

// New serves the directory dir. Every file is opened through an os.Root, so no
// path, however it is encoded and whatever symlinks the tree holds, reaches a
// file outside dir. Access log lines go to accessLog; nil turns the log off.
func New(dir string, accessLog io.Writer) (*Server, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}

	s := &Server{root: root, now: time.Now}
	if accessLog != nil {
		s.log = newAccessLog(accessLog)
	}

	return s, nil
}

// Close releases the site directory.
func (s *Server) Close() error {
	return s.root.Close()
}

// The security headers go on every answer, errors included ("always" in nginx).
// Strict-Transport-Security: the site is HTTPS only (the ingress redirects plain
// HTTP); browsers ignore the header over HTTP.
func setSecurityHeaders(h http.Header) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Strict-Transport-Security", "max-age=31536000")
	h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
}

const (
	healthzPath  = "/healthz"
	notFoundPage = "/404.html"
	assetsPrefix = "/assets/"
	tilesPrefix  = "/assets/tiles/"
	indexFile    = "index.html"
)

var (
	// One address per page: /erangel/ -> /erangel. The capture is limited to what
	// a page name can contain: it goes into the Location header, and "/\evil.com/"
	// would otherwise redirect off the site (a browser reads "/\evil.com" as
	// "//evil.com", another host).
	trailingSlash = regexp.MustCompile(`^/([a-z0-9-]+)/$`)

	// And /erangel/index.html -> /erangel, /index.html -> /. These are matched on
	// the address as requested, not as decoded: every page is served from its
	// index.html, and /%69ndex.html is that file under another spelling, served
	// as it is (as nginx did).
	pageIndex = regexp.MustCompile(`^/([a-z0-9-]+)/index\.html$`)
)

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := s.now()
	rw := &recorder{ResponseWriter: w}

	quiet := s.serve(rw, r)
	if s.log != nil && !quiet {
		s.log.write(r, rw, start)
	}
}

// serve answers the request and reports whether it stays out of the access log.
func (s *Server) serve(w http.ResponseWriter, r *http.Request) bool {
	setSecurityHeaders(w.Header())

	// nginx reads a request line into one 8 KiB buffer and answers 414 when it
	// does not fit; the same limit, so a crawler sees the same status.
	if requestLineTooLong(r) {
		writeError(w, r, http.StatusRequestURITooLong)

		return false
	}

	t, ok := requestTarget(r)
	if !ok {
		writeError(w, r, http.StatusBadRequest)

		return false
	}

	p, ok := normalize(t.path)
	if !ok {
		writeError(w, r, http.StatusBadRequest)

		return false
	}

	// The probes hit /healthz every few seconds and a page of the map loads
	// hundreds of tiles: neither is worth a log line.
	quiet := p == healthzPath || strings.HasPrefix(p, tilesPrefix)

	// A static site has nothing to do with any other method. nginx answered 405
	// for files and let some locations (/healthz, the redirects, a missing
	// address) answer any method; here every address answers 405.
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, r, http.StatusMethodNotAllowed)

		return quiet
	}

	s.route(w, r, p, t)

	return quiet
}

// target is the request target: the path as the client sent it (still
// encoded), the decoded path and the query string.
type target struct {
	raw, path, query string
}

// requestTarget splits the request target. A fragment is cut off: browsers
// never send one, nginx ignored it, net/http would keep it in the path.
func requestTarget(r *http.Request) (target, bool) {
	u := r.URL

	uri := r.RequestURI
	if uri == "" {
		uri = u.RequestURI()
	}

	if i := strings.IndexByte(uri, '#'); i >= 0 {
		uri = uri[:i]

		parsed, err := url.ParseRequestURI(uri)
		if err != nil {
			return target{}, false
		}

		u = parsed
	}

	raw := uri
	if !strings.HasPrefix(raw, "/") {
		// absolute form (GET http://host/path): the path is what matters
		raw = u.EscapedPath()
	} else if i := strings.IndexByte(raw, '?'); i >= 0 {
		raw = raw[:i]
	}

	return target{raw: raw, path: u.Path, query: u.RawQuery}, true
}

// route picks the answer for the normalized path p, in the order nginx matched
// its locations: the server-level redirects first, then exact addresses, the
// /assets/ prefix, the trailing-slash pattern, and the pages.
func (s *Server) route(w http.ResponseWriter, r *http.Request, p string, t target) {
	if p == healthzPath {
		h := w.Header()
		h.Set("Content-Type", "text/plain")
		h.Set("Content-Length", "2")
		w.WriteHeader(http.StatusOK)

		if r.Method != http.MethodHead {
			_, _ = io.WriteString(w, "ok")
		}

		return
	}

	if to, ok := indexRedirect(t.raw); ok {
		redirect(w, r, to, t.query, p)

		return
	}

	switch {
	case p == notFoundPage:
		// the page that answers every unknown address is not an address itself
		s.notFound(w, r)
	case strings.HasPrefix(p, assetsPrefix):
		// Missing hashed build artifacts and tiles are a plain 404: never the home
		// page (a script or a tile that turns out to be HTML), and not the 404 page
		// either, which no script loader or map layer shows to anyone.
		s.serveAsset(w, r, p)
	default:
		if m := trailingSlash.FindStringSubmatch(p); m != nil {
			redirect(w, r, "/"+m[1], t.query, p)

			return
		}

		s.servePage(w, r, p)
	}
}

func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request, p string) {
	f, ok := s.open(p)
	if !ok {
		writeError(w, r, http.StatusNotFound)

		return
	}
	defer f.Close()

	serveFile(w, r, f, p)
}

// servePage serves / and /<map> from their prerendered index.html and every
// other file of the site as it is. An address that is not a page answers 404
// with the 404 page, so search engines do not index typos as copies of the home
// page.
func (s *Server) servePage(w http.ResponseWriter, r *http.Request, p string) {
	candidates := []string{p, p + "/" + indexFile}
	if strings.HasSuffix(p, "/") {
		candidates = []string{p + indexFile}
	}

	for _, c := range candidates {
		if f, ok := s.open(c); ok {
			defer f.Close()

			serveFile(w, r, f, c)

			return
		}
	}

	s.notFound(w, r)
}

// indexRedirect maps a requested /index.html or /<name>/index.html to its page.
func indexRedirect(requested string) (string, bool) {
	if requested == "/"+indexFile {
		return "/", true
	}

	if m := pageIndex.FindStringSubmatch(requested); m != nil {
		return "/" + m[1], true
	}

	return "", false
}

// redirect answers 301 with a relative Location: behind the ingress the server
// does not know the public scheme and port. The query string goes along.
// Cache-Control follows the requested path, as on any other success.
func redirect(w http.ResponseWriter, r *http.Request, to, query, p string) {
	if query != "" {
		to += "?" + query
	}

	h := w.Header()
	h.Set("Location", to)

	if cc := cacheControl(p); cc != "" {
		h.Set("Cache-Control", cc)
	}

	writeError(w, r, http.StatusMovedPermanently)
}

// requestLineTooLong reports whether "METHOD URI PROTO\r\n" exceeds 8 KiB.
func requestLineTooLong(r *http.Request) bool {
	const maxRequestLine = 8 << 10

	return len(r.Method)+1+len(r.RequestURI)+1+len(r.Proto)+2 > maxRequestLine
}

// normalize resolves the decoded path the way nginx did before matching it:
// repeated slashes merge, "." and ".." segments resolve, and a path that ends in
// a directory ("/", "/.", "/..") keeps its trailing slash. A NUL byte, a ".."
// above the root or a path that does not start with "/" is a bad request.
func normalize(p string) (string, bool) {
	if !strings.HasPrefix(p, "/") || strings.IndexByte(p, 0) >= 0 {
		return "", false
	}

	parts := strings.Split(p[1:], "/")
	segs := make([]string, 0, len(parts))
	dir := false

	for i, seg := range parts {
		last := i == len(parts)-1

		switch seg {
		case "", ".":
			dir = last
		case "..":
			if len(segs) == 0 {
				return "", false
			}

			segs = segs[:len(segs)-1]
			dir = last
		default:
			segs = append(segs, seg)
			dir = false
		}
	}

	out := "/" + strings.Join(segs, "/")
	if dir && len(segs) > 0 {
		out += "/"
	}

	return out, true
}

// open opens the regular file at the normalized path p. Directories, dotfiles
// and anything that cannot be opened count as missing: no directory listings,
// no .git or .env, ever. That also keeps /.well-known/ from ever being served,
// which is fine here: the site publishes nothing there, and cert-manager answers
// its ACME challenges from a solver pod of its own, not through this server.
func (s *Server) open(p string) (*os.File, bool) {
	if strings.HasSuffix(p, "/") || strings.Contains(p, "/.") {
		return nil, false
	}

	f, err := s.root.Open(strings.TrimPrefix(p, "/"))
	if err != nil {
		return nil, false
	}

	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()

		return nil, false
	}

	return f, true
}

// notFound answers 404 with the body of 404.html: never cached (it carries no
// Cache-Control), compressed like any page, without validators or ranges.
func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	f, ok := s.open(notFoundPage)
	if !ok {
		writeError(w, r, http.StatusNotFound)

		return
	}
	defer f.Close()

	serveErrorPage(w, r, f, http.StatusNotFound)
}
