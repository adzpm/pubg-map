// Command parity sends the same requests to two running builds of the site
// (the old one and the new one) and reports every difference in what a
// browser, a crawler or a cache sees: the status, the headers that matter and
// a hash of the body (decompressed, with multipart boundaries masked).
//
//	go run ./scripts/parity -old http://127.0.0.1:18080 -new http://127.0.0.1:18081
//
// Requests are written to the socket as they are, so hostile paths (//evil.com/,
// /\evil.com/, %2e%2e, %00) reach the servers unnormalized. Differences that are
// known and accepted are listed in accepted() with the reason; the run fails on
// any other.
package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

var errUnexplained = errors.New("unexplained differences")

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "parity:", err)
		os.Exit(1)
	}
}

func run() error {
	oldURL := flag.String("old", "http://127.0.0.1:18080", "the reference build (nginx)")
	newURL := flag.String("new", "http://127.0.0.1:18081", "the build under test")
	tiles := flag.String("tiles", "web/public/assets/tiles", "the tile tree the images were built with")
	verbose := flag.Bool("v", false, "print every request, not only differences")

	flag.Parse()

	a, err := newTarget(*oldURL)
	if err != nil {
		return err
	}

	b, err := newTarget(*newURL)
	if err != nil {
		return err
	}

	paths, err := discover(a, *tiles)
	if err != nil {
		return err
	}

	biggest, err := largestScript(a, paths)
	if err != nil {
		return err
	}

	reqs := buildRequests(paths)
	reqs = append(reqs, manyRanges(biggest)...)

	var identical, acceptedCount, unexplained int

	reasons := map[string]int{}

	for _, rq := range reqs {
		ra, err := a.do(rq)
		if err != nil {
			return fmt.Errorf("old %s: %w", rq, err)
		}

		rb, err := b.do(rq)
		if err != nil {
			return fmt.Errorf("new %s: %w", rq, err)
		}

		diffs := compare(ra, rb)
		if len(diffs) == 0 {
			identical++

			if *verbose {
				fmt.Printf("same  %s -> %d\n", rq, ra.status)
			}

			continue
		}

		reason, ok := accepted(rq, ra, rb, diffs)
		if ok {
			acceptedCount++
			reasons[reason]++

			if *verbose {
				fmt.Printf("ok    %s: %s (%s)\n", rq, strings.Join(diffs, "; "), reason)
			}

			continue
		}

		unexplained++

		fmt.Printf("DIFF  %s: %s\n", rq, strings.Join(diffs, "; "))
	}

	fmt.Printf("\n%d requests: %d identical, %d with accepted differences, %d unexplained\n",
		len(reqs), identical, acceptedCount, unexplained)

	keys := make([]string, 0, len(reasons))
	for k := range reasons {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	for _, k := range keys {
		fmt.Printf("  %3d  %s\n", reasons[k], k)
	}

	if unexplained > 0 {
		return errUnexplained
	}

	return nil
}

// request is one raw HTTP request. Header values may hold {etag}, {weak},
// {lm} and {lm+1}: they are replaced by the validators each server sent for
// the same path, so conditional requests are valid against both.
type request struct {
	method  string
	target  string
	proto   string
	headers []string
	// validatorsOf is the path whose validators fill the placeholders
	validatorsOf string
}

func (rq request) String() string {
	t := rq.target
	if len(t) > 60 {
		t = fmt.Sprintf("%s...(%d bytes)", t[:40], len(t))
	}

	s := rq.method + " " + t
	if rq.proto != "HTTP/1.1" {
		s += " " + rq.proto
	}

	if len(rq.headers) > 0 {
		s += " [" + strings.Join(rq.headers, ", ") + "]"
	}

	return s
}

type response struct {
	status int
	header http.Header
	body   []byte
}

type target struct {
	addr       string
	validators map[string][2]string
}

func newTarget(base string) (*target, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}

	return &target{addr: u.Host, validators: map[string][2]string{}}, nil
}

// do sends rq over a fresh connection and reads the answer.
func (t *target) do(rq request) (*response, error) {
	var hdrs []string

	if rq.validatorsOf != "" {
		v, err := t.validatorsFor(rq.validatorsOf)
		if err != nil {
			return nil, err
		}

		for _, h := range rq.headers {
			hdrs = append(hdrs, fillValidators(h, v))
		}
	} else {
		hdrs = rq.headers
	}

	return t.raw(rq.method, rq.target, rq.proto, hdrs)
}

func fillValidators(h string, v [2]string) string {
	etag, lm := v[0], v[1]

	later := ""
	if t, err := http.ParseTime(lm); err == nil {
		later = t.Add(time.Second).UTC().Format(http.TimeFormat)
	}

	return strings.NewReplacer("{etag}", etag, "{weak}", "W/"+etag, "{lm+1}", later, "{lm}", lm).Replace(h)
}

func (t *target) validatorsFor(p string) ([2]string, error) {
	if v, ok := t.validators[p]; ok {
		return v, nil
	}

	res, err := t.raw(http.MethodGet, p, "HTTP/1.1", nil)
	if err != nil {
		return [2]string{}, err
	}

	v := [2]string{res.header.Get("ETag"), res.header.Get("Last-Modified")}
	t.validators[p] = v

	return v, nil
}

func (t *target) raw(method, target, proto string, headers []string) (*response, error) {
	dialer := &net.Dialer{Timeout: 5 * time.Second}

	conn, err := dialer.DialContext(context.Background(), "tcp", t.addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))

	var b strings.Builder

	fmt.Fprintf(&b, "%s %s %s\r\nHost: localhost\r\nUser-Agent: parity\r\nConnection: close\r\n", method, target, proto)

	for _, h := range headers {
		b.WriteString(h + "\r\n")
	}

	b.WriteString("\r\n")

	if _, err := io.WriteString(conn, b.String()); err != nil {
		return nil, err
	}

	res, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: method})
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}

	return &response{status: res.StatusCode, header: res.Header, body: body}, nil
}

// compared are the headers whose values must match.
var compared = []string{
	"Content-Type", "Cache-Control", "Location", "Content-Encoding", "Vary", "Content-Range",
	"X-Content-Type-Options", "Strict-Transport-Security", "Referrer-Policy",
}

var boundary = regexp.MustCompile(`boundary=([0-9A-Za-z'()+_,\-./:=?]+)`)

func compare(a, b *response) []string {
	var diffs []string

	if a.status != b.status {
		diffs = append(diffs, fmt.Sprintf("status %d != %d", a.status, b.status))
	}

	for _, h := range compared {
		va, vb := a.header.Get(h), b.header.Get(h)
		if h == "Content-Type" {
			va, vb = boundary.ReplaceAllString(va, "boundary=B"), boundary.ReplaceAllString(vb, "boundary=B")
		}

		if va != vb {
			diffs = append(diffs, fmt.Sprintf("%s %q != %q", h, va, vb))
		}
	}

	// the length of a compressed body depends on the compressor
	if a.header.Get("Content-Encoding") == "" && b.header.Get("Content-Encoding") == "" {
		if va, vb := a.header.Get("Content-Length"), b.header.Get("Content-Length"); va != vb {
			diffs = append(diffs, fmt.Sprintf("Content-Length %q != %q", va, vb))
		}
	}

	// validators differ in value (the build time is in them), not in kind
	for _, h := range []string{"ETag", "Last-Modified"} {
		if ka, kb := validatorKind(a.header.Get(h)), validatorKind(b.header.Get(h)); ka != kb {
			diffs = append(diffs, fmt.Sprintf("%s %s != %s", h, ka, kb))
		}
	}

	if ha, hb := bodyHash(a), bodyHash(b); ha != hb {
		diffs = append(diffs, fmt.Sprintf("body %s (%d bytes) != %s (%d bytes)", ha, len(a.body), hb, len(b.body)))
	}

	return diffs
}

func validatorKind(v string) string {
	switch {
	case v == "":
		return "none"
	case strings.HasPrefix(v, "W/"):
		return "weak"
	default:
		return "present"
	}
}

func bodyHash(r *response) string {
	body := r.body

	if r.header.Get("Content-Encoding") == "gzip" && len(body) > 0 {
		zr, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return "bad-gzip"
		}

		plain, err := io.ReadAll(zr)
		if err != nil {
			return "bad-gzip"
		}

		body = plain
	}

	if m := boundary.FindStringSubmatch(r.header.Get("Content-Type")); m != nil {
		body = bytes.ReplaceAll(body, []byte(m[1]), []byte("B"))
	}

	sum := sha256.Sum256(body)

	return hex.EncodeToString(sum[:6])
}

// discover lists the files of the site: the pages from the sitemap, what the
// home page, its CSS and the service worker reference, and a sample of tiles.
func discover(t *target, tiles string) ([]string, error) {
	seen := map[string]bool{}

	var paths []string

	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}

	for _, p := range []string{
		"/", "/robots.txt", "/llms.txt", "/sitemap.xml", "/favicon.svg", "/manifest.webmanifest",
		"/sw.js", "/registerSW.js",
	} {
		add(p)
	}

	get := func(p string) (string, error) {
		res, err := t.raw(http.MethodGet, p, "HTTP/1.1", nil)
		if err != nil {
			return "", err
		}

		return string(res.body), nil
	}

	sitemap, err := get("/sitemap.xml")
	if err != nil {
		return nil, err
	}

	for _, m := range regexp.MustCompile(`<loc>https?://[^/<]+(/[^<]*)</loc>`).FindAllStringSubmatch(sitemap, -1) {
		add(m[1])

		if name := strings.Trim(m[1], "/"); name != "" {
			add("/og/" + name + ".jpg")
		}
	}

	refs := regexp.MustCompile(`(?:src|href)="(/[^"]+)"|url\((/[^)]+)\)|"(workbox-[^"]+\.js)"`)

	for _, src := range []string{"/", "/sw.js"} {
		body, err := get(src)
		if err != nil {
			return nil, err
		}

		for _, m := range refs.FindAllStringSubmatch(body, -1) {
			p := m[1] + m[2]
			if m[3] != "" {
				p = "/" + m[3]
			}

			add(p)

			if strings.HasSuffix(p, ".css") {
				css, err := get(p)
				if err != nil {
					return nil, err
				}

				for _, c := range refs.FindAllStringSubmatch(css, -1) {
					add(c[1] + c[2])
				}
			}
		}
	}

	sample, err := sampleTiles(tiles)
	if err != nil {
		return nil, err
	}

	for _, p := range sample {
		add(p)
	}

	return paths, nil
}

// sampleTiles picks each map's info.json and the first and last tile of each
// zoom level of every map.
func sampleTiles(dir string) ([]string, error) {
	var files []string

	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}

		files = append(files, "/assets/tiles/"+filepath.ToSlash(rel))

		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Strings(files)

	first := map[string]string{}
	last := map[string]string{}

	var picked []string

	for _, f := range files {
		if strings.HasSuffix(f, "/info.json") {
			picked = append(picked, f)

			continue
		}

		level := f[:strings.LastIndex(f[:strings.LastIndex(f, "/")], "/")]
		if _, ok := first[level]; !ok {
			first[level] = f
		}

		last[level] = f
	}

	for _, m := range []map[string]string{first, last} {
		for _, f := range m {
			if !slices.Contains(picked, f) {
				picked = append(picked, f)
			}
		}
	}

	sort.Strings(picked)

	return picked, nil
}

const gz = "Accept-Encoding: gzip"

// largestScript is the largest JavaScript file of the site, by Content-Length.
func largestScript(t *target, paths []string) (string, error) {
	best, size := "", int64(-1)

	for _, p := range paths {
		if !strings.HasSuffix(p, ".js") {
			continue
		}

		res, err := t.raw(http.MethodHead, p, "HTTP/1.1", nil)
		if err != nil {
			return "", err
		}

		if n, err := strconv.ParseInt(res.header.Get("Content-Length"), 10, 64); err == nil && n > size {
			best, size = p, n
		}
	}

	return best, nil
}

// manyRanges asks the largest script for about 1,200 and 11,000 ranges at once:
// a request that once made the server allocate hundreds of megabytes. nginx
// answers the first with the whole file (its guard against many ranges) and
// the second with 400 (its header line limit); the server must answer both
// with the whole file and stay small.
func manyRanges(p string) []request {
	reqs := make([]request, 0, 6)

	for _, n := range []int{1200, 11000} {
		rg := "Range: bytes=" + strings.TrimSuffix(strings.Repeat("-1,", n), ",")
		reqs = append(reqs,
			request{method: http.MethodGet, target: p, proto: "HTTP/1.1", headers: []string{rg}},
			request{method: http.MethodGet, target: p, proto: "HTTP/1.1", headers: []string{rg, gz}},
			request{method: http.MethodHead, target: p, proto: "HTTP/1.1", headers: []string{rg}},
		)
	}

	return reqs
}

func buildRequests(paths []string) []request {
	var reqs []request

	add := func(method, target string, headers ...string) {
		reqs = append(reqs, request{method: method, target: target, proto: "HTTP/1.1", headers: headers})
	}

	// every file and every kind of address, with and without compression
	addresses := slices.Clone(paths)
	addresses = append(addresses,
		"/erangel/", "/erangel/?a=1&b=2", "/erangel/?", "/index.html", "/index.html?x=1", "/index.html?",
		"/erangel/index.html", "/erangel/index.html?x=1", "/foo/index.html", "/assets/index.html",
		"/nope", "/404.html", "/404.html/", "/og", "/og/", "/assets", "/assets/", "/assets/tiles",
		"/assets/tiles/", "/assets/tiles/erangel", "/assets/tiles/erangel/", "/assets/missing.js",
		"/assets/missing.css", "/assets/tiles/erangel/9/9/9.webp", "/assets/tiles/nope/info.json",
		"/healthz", "/healthz/", "/healthz?x", "/robots.txt/", "/Erangel", "/ERANGEL/", "/erangel/index.html/",
		"/manifest.webmanifest/", "/sw.js?v=1", "/og/nope.jpg", "/workbox-nope.js",
	)

	for _, p := range addresses {
		add(http.MethodGet, p)
		add(http.MethodGet, p, gz)
		add(http.MethodHead, p)
		add(http.MethodHead, p, gz)
	}

	// hostile and odd paths
	long := func(n int) string { return "/" + strings.Repeat("a", n) }
	for _, p := range []string{
		"//evil.com/", "/\\evil.com/", "/%5Cevil.com/", "/%5cevil.com", "/%2Fevil.com/", "/%2fevil.com",
		"///evil.com/", "/erangel%2Findex.html", "/erangel%2F", "/%65rangel/", "/%69ndex.html",
		"/erangel%2Findex%2ehtml", "/../etc/passwd", "/%2e%2e/etc/passwd", "/%2E%2E/%2E%2E/etc/passwd",
		"/assets/..%2f..%2fetc/passwd", "/assets/tiles/../../../etc/passwd", "/og/../robots.txt",
		"/og/./erangel.jpg", "/erangel/.", "/erangel/..", "/erangel/../", "/erangel//", "/.", "/..", "/./",
		"///", "/%00", "/robots.txt%00.html", "/%zz", "/%2", "/%252e%252e/", "/.htaccess", "/.env",
		"/a/.git/config", "/assets/.hidden", "/.well-known/security.txt", "/erangel/../erangel/",
		"/assets/tiles/erangel/../erangel/info.json", "/%2e/robots.txt", "/robots.txt;x", "/robots.txt?",
		"/robots.txt#frag", "/index.html%3Fx", "/erangel%3F/", "/%C0%AE%C0%AE/etc/passwd", "/%c3%a9",
		"/erangel/%2e%2e/robots.txt",
		long(1000), long(8176), long(8177), long(20000), "/?" + strings.Repeat("q", 8175),
		"/?" + strings.Repeat("q", 8176),
	} {
		add(http.MethodGet, p)
		add(http.MethodGet, p, gz)
	}

	// absolute-form request targets
	add(http.MethodGet, "http://localhost/erangel/")
	add(http.MethodGet, "http://localhost/index.html")
	add(http.MethodGet, "http://localhost/erangel")

	// compression negotiation
	for _, ae := range []string{
		"gzip;q=0", "GZIP", "deflate, gzip", "gzip, deflate, br", "gzip;q=0.5", "gzip;q=0.000",
		"gzip;q=1.5", "gzip; q=1", "br", "x-gzip", "*", "identity", "identity, gzip;q=0",
		"gzip;level=1", "gzipx", "nogzip", " gzip",
	} {
		add(http.MethodGet, "/", "Accept-Encoding: "+ae)
	}

	add(http.MethodGet, "/", gz, "Via: 1.1 proxy")
	reqs = append(reqs, request{method: http.MethodGet, target: "/", proto: "HTTP/1.0", headers: []string{gz}})
	reqs = append(reqs, request{method: http.MethodGet, target: "/robots.txt", proto: "HTTP/1.0"})

	reqs = append(reqs, rangeRequests(paths)...)
	reqs = append(reqs, conditionalRequests(paths)...)

	// other methods
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH", "OPTIONS", "TRACE", "CONNECT", "FOO"} {
		for _, p := range []string{"/", "/robots.txt", "/nope", "/erangel/", "/index.html", "/healthz", "/assets/nope.js"} {
			add(m, p)
		}
	}

	return reqs
}

func pick(paths []string, suffix string) string {
	for _, p := range paths {
		if strings.HasSuffix(p, suffix) {
			return p
		}
	}

	return ""
}

func rangeRequests(paths []string) []request {
	reqs := make([]request, 0, 64*6)

	files := []string{"/", "/robots.txt", pick(paths, ".webp"), pick(paths, ".jpg"), pick(paths, ".js"), "/nope"}

	for _, p := range files {
		for _, rg := range []string{
			"bytes=0-9", "bytes=-10", "bytes=10-", "bytes=0-0", "bytes=0-1,5-6", "bytes=0-10,5-20,30-",
			"bytes=99999999-", "bytes=abc", "bytes=5-2", "bytes=-0", "bytes=0-99999999", "items=0-1",
			"BYTES=0-1", "bytes= 0 - 1 , 3 - 4", "bytes=0-1,", "bytes=,0-1", "bytes=0-1 x",
			"bytes=99999999999999999999-", "bytes=0-1,99999999-", "bytes=-00", "bytes=0-1,-0",
		} {
			for _, extra := range [][]string{nil, {gz}} {
				h := append([]string{"Range: " + rg}, extra...)
				reqs = append(reqs, request{method: http.MethodGet, target: p, proto: "HTTP/1.1", headers: h})
			}
		}

		reqs = append(reqs,
			request{method: http.MethodHead, target: p, proto: "HTTP/1.1", headers: []string{"Range: bytes=0-9"}},
			request{method: http.MethodHead, target: p, proto: "HTTP/1.1", headers: []string{"Range: bytes=0-1,3-4"}},
		)

		for _, ir := range []string{"{etag}", "{weak}", `"other"`, "{lm}", "{lm+1}", "garbage"} {
			reqs = append(reqs, request{
				method: http.MethodGet, target: p, proto: "HTTP/1.1", validatorsOf: p,
				headers: []string{"Range: bytes=0-9", "If-Range: " + ir},
			})
		}
	}

	return reqs
}

func conditionalRequests(paths []string) []request {
	reqs := make([]request, 0, 32*7)

	files := []string{"/", "/erangel", "/robots.txt", pick(paths, ".webp"), pick(paths, ".js"), "/nope", "/assets/nope.js"}

	for _, p := range files {
		for _, hs := range [][]string{
			{"If-Modified-Since: {lm}"},
			{"If-Modified-Since: {lm+1}"},
			{"If-Modified-Since: Thu, 01 Jan 1970 00:00:00 GMT"},
			{"If-Modified-Since: garbage"},
			{"If-None-Match: {etag}"},
			{"If-None-Match: {weak}"},
			{"If-None-Match: *"},
			{`If-None-Match: "other"`},
			{`If-None-Match: "other", {etag}`},
			{`If-None-Match: "other" , {weak} `},
			{`If-None-Match: "other"`, "If-Modified-Since: {lm}"},
			{"If-None-Match: {etag}", "If-Modified-Since: {lm+1}"},
			{"If-None-Match: {etag}", "If-Modified-Since: {lm}"},
			{"If-None-Match: {etag}", gz},
			{"If-None-Match: {weak}", gz},
			{"If-Modified-Since: {lm}", gz},
			{`If-Match: "other"`},
			{"If-Match: {etag}"},
			{"If-Match: {weak}"},
			{"If-Match: *"},
			{"If-Unmodified-Since: Thu, 01 Jan 1970 00:00:00 GMT"},
			{"If-Unmodified-Since: {lm}"},
			{"If-Unmodified-Since: garbage"},
			{"If-None-Match: {etag}", "Range: bytes=0-9"},
		} {
			reqs = append(reqs, request{method: http.MethodGet, target: p, proto: "HTTP/1.1", headers: hs, validatorsOf: p})
		}

		reqs = append(reqs, request{
			method: http.MethodHead, target: p, proto: "HTTP/1.1",
			headers: []string{"If-None-Match: {etag}"}, validatorsOf: p,
		})
	}

	return reqs
}

// accepted explains the differences between the two builds that are known and
// intended; anything else fails the run.
func accepted(rq request, a, b *response, diffs []string) (string, bool) {
	only := func(fields ...string) bool {
		for _, d := range diffs {
			if !slices.ContainsFunc(fields, func(f string) bool { return strings.HasPrefix(d, f+" ") }) {
				return false
			}
		}

		return true
	}

	rangeReason := rangeAccepted(rq, a, b, only)

	switch {
	case rq.method != http.MethodGet && rq.method != http.MethodHead && b.status == http.StatusMethodNotAllowed:
		return "other methods: 405 on every address (nginx: 200 on /healthz, 301 on redirects, " +
			"the 404 page on missing addresses, 400 for CONNECT)", true

	case a.status == http.StatusNotFound && b.status == http.StatusNotFound && isAssetPath(rq.target) &&
		builtinPage(b) && only("Content-Encoding", "Vary", "Content-Length", "ETag", "body"):
		return "missing file under /assets/: a plain 404 instead of the 404 page", true

	case a.status == http.StatusBadRequest && b.status == http.StatusBadRequest &&
		strings.HasPrefix(b.header.Get("Content-Type"), "text/plain"):
		return "malformed percent-escape: net/http answers 400 itself, without the security headers", true

	case rangeReason != "":
		return rangeReason, true

	case odd(rq, "Accept-Encoding", plainAcceptEncoding):
		return "Accept-Encoding no browser sends (q-values above 1, unknown parameters): " +
			"a simple token check instead of nginx's parser", true

	case a.status == b.status && builtinPage(a) && builtinPage(b) && only("Content-Length", "body"):
		return "built-in status page (" + http.StatusText(a.status) + "): no nginx signature line", true
	}

	return "", false
}

// rangeAccepted explains the differences of a Range request, or is empty.
// They are the answers of net/http's ServeContent, accepted for exactly the
// cases below: a regression in the answer to one plain range is not.
func rangeAccepted(rq request, a, b *response, only func(fields ...string) bool) string {
	switch {
	case emptySuffix(rq, a, b, only):
		return "Range bytes=-0, a suffix of 0 bytes no client sends: nginx skipped it (416 when nothing else " +
			"was asked for), net/http answers 206 without a body or adds an empty part to the list"

	case a.status == http.StatusRequestedRangeNotSatisfiable && b.status == http.StatusRequestedRangeNotSatisfiable &&
		strings.HasPrefix(b.header.Get("Content-Type"), "text/plain") &&
		only("Content-Type", "Cache-Control", "Content-Length", "body", "Content-Range") &&
		(b.header.Get("Content-Range") == "" || b.header.Get("Content-Range") == a.header.Get("Content-Range")):
		return "unsatisfiable or malformed Range: net/http's 416 (a short text/plain body, no Cache-Control, " +
			"no Content-Range when the header does not parse)"

	case a.status == http.StatusPartialContent && b.status == http.StatusPartialContent &&
		multipart(a) && multipart(b) && only("Content-Length", "body"):
		return "several ranges: net/http's multipart layout"

	case rangeStatusDiffers(rq, a, b):
		return "Range no browser sends, parsed by net/http otherwise than by nginx (BYTES=, items=, an empty " +
			"range in the list, more than 200 parts answered with the whole file)"
	}

	return ""
}

// emptySuffix reports whether rq asks for a suffix of 0 bytes and both answers
// are exactly the ones nginx and net/http give it: alone, nginx's 416 against
// net/http's 206 with no body and "Content-Range: bytes <size>-<size-1>/<size>";
// after a range, nginx's 206 for that range against net/http's multipart 206.
func emptySuffix(rq request, a, b *response, only func(fields ...string) bool) bool {
	rg, _ := header(rq, "Range")
	n := size(a, b)

	switch rg {
	case "bytes=-0", "bytes=-00":
		last, err := strconv.ParseInt(n, 10, 64)

		return err == nil && a.status == http.StatusRequestedRangeNotSatisfiable &&
			a.header.Get("Content-Range") == "bytes */"+n &&
			b.status == http.StatusPartialContent && b.header.Get("Content-Length") == "0" &&
			b.header.Get("Content-Range") == fmt.Sprintf("bytes %s-%d/%s", n, last-1, n) &&
			only("status", "Content-Type", "Content-Range", "Content-Length", "ETag", "Last-Modified", "body")

	case "bytes=0-1,-0":
		return a.status == http.StatusPartialContent && a.header.Get("Content-Range") == "bytes 0-1/"+n &&
			b.status == http.StatusPartialContent && multipart(b) &&
			only("Content-Type", "Content-Range", "Content-Length", "body")
	}

	return false
}

// rangeStatus lists the Range headers that net/http answers with another
// status than nginx did, and both statuses (nginx, then net/http).
var rangeStatus = map[string][2]int{
	// net/http matches the unit case-sensitively
	"BYTES=0-1": {http.StatusPartialContent, http.StatusRequestedRangeNotSatisfiable},
	// an unknown unit: nginx ignored the header, net/http refuses it
	"items=0-1": {http.StatusOK, http.StatusRequestedRangeNotSatisfiable},
	// an empty range in the list: nginx refused the header, net/http skips it
	"bytes=0-1,": {http.StatusRequestedRangeNotSatisfiable, http.StatusPartialContent},
	"bytes=,0-1": {http.StatusRequestedRangeNotSatisfiable, http.StatusPartialContent},
}

// rangeStatusDiffers reports whether rq is one of the requests in rangeStatus
// and both answers have the statuses listed there, or rq asks for more than 200
// ranges, nginx refused its header line (400) and net/http answered with the
// whole file.
func rangeStatusDiffers(rq request, a, b *response) bool {
	rg, ok := header(rq, "Range")
	if !ok {
		return false
	}

	if st, ok := rangeStatus[rg]; ok {
		if b.status == http.StatusPartialContent && b.header.Get("Content-Range") != "bytes 0-1/"+size(a, b) {
			return false
		}

		return a.status == st[0] && b.status == st[1]
	}

	return strings.Count(rg, ",") >= 200 && a.status == http.StatusBadRequest && b.status == http.StatusOK
}

// size is the length of the file both answers are about, from net/http's
// Content-Range ("bytes 0-1/<size>") or nginx's ("bytes */<size>").
func size(a, b *response) string {
	for _, r := range []*response{b, a} {
		if _, n, ok := strings.Cut(r.header.Get("Content-Range"), "/"); ok {
			return n
		}
	}

	return ""
}

func multipart(r *response) bool {
	return strings.HasPrefix(r.header.Get("Content-Type"), "multipart/byteranges;")
}

// header is the value of the header name in rq.
func header(rq request, name string) (string, bool) {
	for _, h := range rq.headers {
		if v, ok := strings.CutPrefix(h, name+": "); ok {
			return v, true
		}
	}

	return "", false
}

// What browsers send: Accept-Encoding lists with q-values from 0 to 1 and no
// other parameters.
var (
	coding              = `[A-Za-z*-]+(\s*;\s*q=(0(\.\d{0,3})?|1(\.0{0,3})?))?`
	plainAcceptEncoding = regexp.MustCompile(`^\s*` + coding + `(\s*,\s*` + coding + `)*\s*$`)
)

// odd reports whether rq carries the header name in a form re does not match.
func odd(rq request, name string, re *regexp.Regexp) bool {
	v, ok := header(rq, name)

	return ok && !re.MatchString(v)
}

// isAssetPath reports whether the request target lies under /assets/ once
// normalized the simple way (the hostile paths are compared without this rule).
func isAssetPath(t string) bool {
	return strings.HasPrefix(t, "/assets/") && !strings.Contains(t, "..") && !strings.Contains(t, "%")
}

// builtinPage reports whether r carries a short generated status page rather
// than a file of the site: text/html, and either the page itself or (HEAD) a
// length that only such a page has.
func builtinPage(r *response) bool {
	if r.header.Get("Content-Type") != "text/html" || r.header.Get("Content-Encoding") != "" {
		return false
	}

	if len(r.body) > 0 {
		return bytes.HasPrefix(r.body, []byte("<html>\r\n<head><title>"))
	}

	n, err := strconv.Atoi(r.header.Get("Content-Length"))

	return err == nil && n < gzipMin
}

// gzipMin is the size below which neither server compresses; every generated
// status page is smaller, every page of the site larger.
const gzipMin = 256
