package server

import (
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
)

// byteRange is a half-open range [start, end) of the file.
type byteRange struct {
	start, end int64
}

type rangeOutcome int

const (
	// rangeNone means no usable Range header: the whole file goes out.
	rangeNone rangeOutcome = iota
	rangeOK
	rangeUnsatisfiable
)

// parseRanges reads the Range header of r the way nginx's range filter did:
//   - only "bytes=" ranges count (in any letter case); other units, a stale
//     If-Range, or ranges that add up to more than the file are ignored and
//     the whole file goes out;
//   - a syntax error, or ranges that all start past the end, is 416;
//   - ranges are clipped to the file, in the order given, overlaps and all.
func parseRanges(r *http.Request, v validators) ([]byteRange, rangeOutcome) {
	spec := r.Header.Get("Range")
	if len(spec) < len("bytes=x") || !strings.EqualFold(spec[:len("bytes=")], "bytes=") {
		return nil, rangeNone
	}

	if ifRange, ok := header(r, "If-Range"); ok && !ifRangeMatches(ifRange, v) {
		return nil, rangeNone
	}

	return parseRangeSpec(spec[len("bytes="):], v.size)
}

// ifRangeMatches compares If-Range with the file: an ETag (it ends in a quote)
// must equal the strong ETag, a date must equal Last-Modified.
func ifRangeMatches(value string, v validators) bool {
	if len(value) >= 2 && strings.HasSuffix(value, `"`) {
		return value == v.etag
	}

	t, err := http.ParseTime(value)

	return err == nil && t.Unix() == v.modified
}

// parseRangeSpec is a port of nginx's ngx_http_range_parse for a file of size
// bytes; spec is what follows "bytes=".
func parseRangeSpec(spec string, size int64) ([]byteRange, rangeOutcome) {
	var (
		ranges []byteRange
		total  int64
	)

	p := &scanner{s: spec}

	for {
		start, end, ok := p.rangeItem(size)
		if !ok {
			return nil, rangeUnsatisfiable
		}

		if start < end {
			ranges = append(ranges, byteRange{start, end})
			total += end - start
		} else if start == 0 {
			// an empty file, or "-0" asked of one
			return nil, rangeNone
		}

		if !p.consume(',') {
			break
		}
	}

	if len(ranges) == 0 {
		return nil, rangeUnsatisfiable
	}

	if total > size {
		return nil, rangeNone
	}

	return ranges, rangeOK
}

// rangeItem reads one "first-last", "first-" or "-suffix" and returns it
// clipped to the file as [start, end).
func (p *scanner) rangeItem(size int64) (int64, int64, bool) {
	var start int64

	p.skipSpaces()

	suffix := p.consume('-')
	if !suffix {
		var ok bool
		if start, ok = p.number(); !ok {
			return 0, 0, false
		}

		p.skipSpaces()

		if !p.consume('-') {
			return 0, 0, false
		}

		p.skipSpaces()

		if p.done() || p.peek() == ',' {
			return start, size, true
		}
	}

	end, ok := p.number()
	if !ok {
		return 0, 0, false
	}

	p.skipSpaces()

	if !p.done() && p.peek() != ',' {
		return 0, 0, false
	}

	if suffix {
		start = 0
		if end < size {
			start = size - end
		}

		end = size - 1
	}

	if end >= size {
		end = size
	} else {
		end++
	}

	return start, end, true
}

// scanner walks a Range header.
type scanner struct {
	s string
	i int
}

func (p *scanner) done() bool { return p.i >= len(p.s) }

func (p *scanner) peek() byte { return p.s[p.i] }

func (p *scanner) consume(c byte) bool {
	if !p.done() && p.s[p.i] == c {
		p.i++

		return true
	}

	return false
}

func (p *scanner) skipSpaces() {
	for p.consume(' ') {
	}
}

// number reads one or more digits; an overflow is a syntax error.
func (p *scanner) number() (int64, bool) {
	const cutoff = math.MaxInt64 / 10

	begin := p.i

	var n int64

	for !p.done() && p.peek() >= '0' && p.peek() <= '9' {
		d := int64(p.peek() - '0')
		if n >= cutoff && (n > cutoff || d > math.MaxInt64%10) {
			return 0, false
		}

		n = n*10 + d
		p.i++
	}

	return n, p.i > begin
}

// boundaries numbers the multipart answers, like nginx's counter.
var boundaries atomic.Uint64

// writeRanges answers 206 with one range as it is, or several as a
// multipart/byteranges body laid out like nginx's.
func writeRanges(w http.ResponseWriter, r *http.Request, f *os.File, ctype string, size int64, ranges []byteRange) {
	h := w.Header()

	if len(ranges) == 1 {
		rg := ranges[0]

		h.Set("Content-Type", ctype)
		h.Set("Content-Length", strconv.FormatInt(rg.end-rg.start, 10))
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", rg.start, rg.end-1, size))
		w.WriteHeader(http.StatusPartialContent)

		if r.Method != http.MethodHead {
			_, _ = io.Copy(w, io.NewSectionReader(f, rg.start, rg.end-rg.start))
		}

		return
	}

	boundary := fmt.Sprintf("%020d", boundaries.Add(1))
	heads := make([]string, len(ranges))
	length := int64(0)

	for i, rg := range ranges {
		heads[i] = fmt.Sprintf("\r\n--%s\r\nContent-Type: %s\r\nContent-Range: bytes %d-%d/%d\r\n\r\n",
			boundary, ctype, rg.start, rg.end-1, size)
		length += int64(len(heads[i])) + rg.end - rg.start
	}

	tail := "\r\n--" + boundary + "--\r\n"
	length += int64(len(tail))

	h.Set("Content-Type", "multipart/byteranges; boundary="+boundary)
	h.Set("Content-Length", strconv.FormatInt(length, 10))
	w.WriteHeader(http.StatusPartialContent)

	if r.Method == http.MethodHead {
		return
	}

	for i, rg := range ranges {
		if _, err := io.WriteString(w, heads[i]); err != nil {
			return
		}

		if _, err := io.Copy(w, io.NewSectionReader(f, rg.start, rg.end-rg.start)); err != nil {
			return
		}
	}

	_, _ = io.WriteString(w, tail)
}
