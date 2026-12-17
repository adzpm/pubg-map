package server

import (
	"path"
	"regexp"
	"strings"
)

// cacheRule is one line of the cache policy: the first rule whose pattern
// matches the path of the served file wins; a path no rule matches gets no
// Cache-Control at all.
type cacheRule struct {
	pattern *regexp.Regexp
	value   string
}

const (
	immutable = "public, max-age=31536000, immutable"
	noCache   = "no-cache"
)

// The cache policy, in the order nginx checked it. Cache-Control only goes on
// successful answers (200, 206, 304 and the redirects): on a 404 a missing tile
// would get its 404 cached for a year by browsers and CDNs.
var cacheRules = []cacheRule{
	// tiles never change under a path: a new tile set gets a new version in info.json
	{regexp.MustCompile(`^/assets/tiles/.+\.webp$`), immutable},
	// info.json carries that version, so it has to be re-read now and then
	{regexp.MustCompile(`^/assets/tiles/.+/info\.json$`), "public, max-age=3600"},
	// hashed build output
	{regexp.MustCompile(`^/assets/.+\.(?:js|css|woff2|woff)$`), immutable},
	{regexp.MustCompile(`^/workbox-.+\.js$`), immutable},
	// the service worker and what installs it must be revalidated on every load
	{regexp.MustCompile(`^/(?:sw\.js|registerSW\.js|manifest\.webmanifest)$`), noCache},
	// the home page and the per-map pages (/erangel is served from /erangel/index.html)
	{regexp.MustCompile(`/index\.html$`), noCache},
	// link preview images
	{regexp.MustCompile(`^/og/.+\.jpg$`), "public, max-age=86400"},
}

// cacheControl is the Cache-Control value for the served path p, or "" for none.
func cacheControl(p string) string {
	for _, rule := range cacheRules {
		if rule.pattern.MatchString(p) {
			return rule.value
		}
	}

	return ""
}

// The content types nginx sent (its stock mime.types), for every extension the
// site ships and a few it may ship one day. No charset parameter, like nginx.
// manifest.webmanifest is application/manifest+json: the stock mime.types has
// no entry for .webmanifest.
var contentTypes = map[string]string{
	".html":        "text/html",
	".css":         "text/css",
	".js":          "application/javascript",
	".json":        "application/json",
	".webmanifest": "application/manifest+json",
	".txt":         "text/plain",
	".xml":         "text/xml",
	".svg":         "image/svg+xml",
	".webp":        "image/webp",
	".jpg":         "image/jpeg",
	".jpeg":        "image/jpeg",
	".png":         "image/png",
	".gif":         "image/gif",
	".avif":        "image/avif",
	".ico":         "image/x-icon",
	".woff":        "font/woff",
	".woff2":       "font/woff2",
	".wasm":        "application/wasm",
}

// contentType is the Content-Type for the served path p; nginx's default_type
// for anything else.
func contentType(p string) string {
	if t, ok := contentTypes[strings.ToLower(path.Ext(p))]; ok {
		return t
	}

	return "application/octet-stream"
}
