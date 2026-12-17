package server

import (
	"net/http"
	"strings"
)

type precondition int

const (
	proceed precondition = iota
	notModified
	preconditionFailed
)

// preconditions evaluates the conditional headers of r against the file, as
// nginx did (its not_modified filter, if_modified_since exact):
//   - If-Unmodified-Since older than the file, or an If-Match that names
//     another version, fails with 412;
//   - otherwise If-Modified-Since and If-None-Match, when present, must both
//     match for a 304: the date exactly (browsers send back the Last-Modified
//     they got), the ETag with a weak comparison (a W/ the client got with a
//     compressed answer still names this file).
func preconditions(r *http.Request, v validators) precondition {
	if value, ok := header(r, "If-Unmodified-Since"); ok {
		t, err := http.ParseTime(value)
		if err != nil || t.Unix() < v.modified {
			return preconditionFailed
		}
	}

	if value, ok := header(r, "If-Match"); ok && !matchETag(value, v.etag, false) {
		return preconditionFailed
	}

	ims, hasIMS := header(r, "If-Modified-Since")
	inm, hasINM := header(r, "If-None-Match")

	if !hasIMS && !hasINM {
		return proceed
	}

	if hasIMS {
		t, err := http.ParseTime(ims)
		if err != nil || t.Unix() != v.modified {
			return proceed
		}
	}

	if hasINM && !matchETag(inm, v.etag, true) {
		return proceed
	}

	return notModified
}

// header returns the first value of the header name and whether it was sent at all.
func header(r *http.Request, name string) (string, bool) {
	values := r.Header.Values(name)
	if len(values) == 0 {
		return "", false
	}

	return values[0], true
}

// matchETag reports whether the list in an If-Match or If-None-Match header
// names etag: "*" matches anything; with weak, a W/ prefix in the list is
// ignored. A port of nginx's ngx_http_test_if_match.
func matchETag(list, etag string, weak bool) bool {
	if list == "*" {
		return true
	}

	for list != "" {
		if weak && len(list) > 2 && strings.HasPrefix(list, "W/") {
			list = list[2:]
		}

		if len(etag) > len(list) {
			return false
		}

		if strings.HasPrefix(list, etag) {
			rest := strings.TrimLeft(list[len(etag):], " \t")
			if rest == "" || rest[0] == ',' {
				return true
			}
		}

		// skip to the next entry
		i := strings.IndexByte(list, ',')
		if i < 0 {
			return false
		}

		list = strings.TrimLeft(list[i:], " \t,")
	}

	return false
}
