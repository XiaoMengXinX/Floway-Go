// Package websearch implements local search, page retrieval and search commands.
package websearch

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

func object(v any) *j.Object { o, _ := v.(*j.Object); return o }

func array(v any) *j.Array { a, _ := v.(*j.Array); return a }

func stringField(o *j.Object, key string) string { s, _ := o.String(key); return s }

func stringOr(o *j.Object, key, fallback string) string {
	if s, ok := o.String(key); ok {
		return s
	}
	return fallback
}

func setText(o *j.Object, key, text string) {
	if text != "" {
		o.Set(key, text)
	}
}

func stringsOf(a *j.Array) []string {
	if a == nil {
		return nil
	}
	out := make([]string, 0, a.Len())
	for _, v := range a.All() {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func stringArray(values []string) *j.Array {
	a := j.NewArray()
	for _, s := range values {
		a.Append(s)
	}
	return a
}

func TruncatePreservingCodePoints(s string, maxChars int) string {
	if j.UTF16Len(s) <= maxChars {
		return s
	}
	return codePointPrefix(s, maxChars)
}

func codePointPrefix(s string, maxChars int) string {
	head := j.Slice(s, 0, maxChars)
	if maxChars > 0 && len(head) >= 3 && head[len(head)-3] == 0xed && head[len(head)-2]&0xf0 == 0xa0 {
		return head[:len(head)-3]
	}
	return head
}

func truncateString(s string, maxChars int) string {
	if j.UTF16Len(s) <= maxChars {
		return s
	}
	return codePointPrefix(s, maxChars) + "…"
}

func TruncateUTF8(content string, maxBytes float64) *j.Object {
	encoded := j.ToWellFormed(content)
	truncated := !(float64(len(encoded)) <= maxBytes)
	if truncated {
		cut := maxBytes
		for cut > 0 {
			if cut != math.Trunc(cut) || cut >= float64(len(encoded)) || encoded[int(cut)]&0xc0 != 0x80 {
				break
			}
			cut--
		}
		content = strings.TrimPrefix(decodeUTF8Replacing([]byte(encoded[:subarrayEnd(len(encoded), cut)])), "\ufeff")
	}
	return j.NewObject(j.M("content", content), j.M("truncated", truncated), j.M("fullContentBytes", j.Int(int64(len(encoded)))))
}

// subarrayEnd applies the end-index rules of TypedArray.prototype.subarray.
func subarrayEnd(length int, end float64) int {
	if math.IsNaN(end) || math.IsInf(end, -1) {
		return 0
	}
	n := math.Trunc(end)
	if n == 0 {
		return 0
	}
	if n < 0 {
		rel := float64(length) + n
		if rel <= 0 {
			return 0
		}
		return int(rel)
	}
	if math.IsInf(end, 1) || n >= float64(length) {
		return length
	}
	return int(n)
}

// decodeUTF8Replacing decodes like the non-fatal TextDecoder: each maximal
// subpart of an ill-formed sequence becomes U+FFFD.
func decodeUTF8Replacing(data []byte) string {
	var out strings.Builder
	for i := 0; i < len(data); {
		c := data[i]
		if c < 0x80 {
			out.WriteByte(c)
			i++
			continue
		}
		need := 0
		lo, hi := byte(0x80), byte(0xbf)
		switch {
		case c >= 0xc2 && c <= 0xdf:
			need = 1
		case c == 0xe0:
			need, lo = 2, 0xa0
		case c >= 0xe1 && c <= 0xec, c >= 0xee && c <= 0xef:
			need = 2
		case c == 0xed:
			need, hi = 2, 0x9f
		case c == 0xf0:
			need, lo = 3, 0x90
		case c >= 0xf1 && c <= 0xf3:
			need = 3
		case c == 0xf4:
			need, hi = 3, 0x8f
		default:
			out.WriteRune(utf8.RuneError)
			i++
			continue
		}
		n := 1
		for ; n <= need; n++ {
			if i+n >= len(data) {
				break
			}
			b := data[i+n]
			l, h := byte(0x80), byte(0xbf)
			if n == 1 {
				l, h = lo, hi
			}
			if b < l || b > h {
				break
			}
		}
		if n <= need {
			out.WriteRune(utf8.RuneError)
			i += n
			continue
		}
		out.Write(data[i : i+need+1])
		i += need + 1
	}
	return out.String()
}

var domainPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)

func lower(s string) string { return j.LowerCase(s) }

func NormalizeDomainEntry(raw string) (string, bool) {
	s := lower(j.Trim(raw))
	if !domainPattern.MatchString(s) {
		return "", false
	}
	return s, true
}

func NormalizeDomainList(raw []string) []string {
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		if d, ok := NormalizeDomainEntry(s); ok {
			out = append(out, d)
		}
	}
	return out
}

func ExtractURLHostname(raw string) (string, bool) {
	u, err := weburl.Parse(raw)
	if err != nil {
		return "", false
	}
	return u.Hostname(), u.Hostname() != ""
}

func isURL(s string) bool {
	u, err := weburl.Parse(s)
	return err == nil && (u.Protocol() == "https:" || u.Protocol() == "http:") && u.Hostname() != ""
}

func comparablePageURL(s string) string {
	u, err := weburl.Parse(s)
	if err != nil {
		return s
	}
	href, _, _ := strings.Cut(u.String(), "#")
	return href
}

func matchesAnyDomain(host string, domains []string) bool {
	for _, d := range domains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

func domains(o *j.Object, key string) []string {
	return NormalizeDomainList(stringsOf(array(o.Field(key))))
}

func IsURLAllowed(raw string, filters *j.Object) bool {
	u, err := weburl.Parse(raw)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if matchesAnyDomain(host, domains(filters, "blockedDomains")) {
		return false
	}
	allowed := domains(filters, "allowedDomains")
	return len(allowed) == 0 || matchesAnyDomain(host, allowed)
}

func FindMatches(text, pattern string, maxMatches, contextChars int) *j.Array {
	out := j.NewArray()
	if pattern == "" {
		return out
	}
	folded, needle := lower(text), lower(pattern)
	size := j.UTF16Len(needle)
	for start := 0; out.Len() < maxMatches; {
		idx := j.IndexOf(folded, needle, start)
		if idx < 0 {
			break
		}
		start = idx + size
		out.Append(j.NewObject(j.M("before", j.Slice(text, max(0, idx-contextChars), idx)), j.M("matched", j.Slice(text, idx, start)), j.M("after", j.Slice(text, start, start+contextChars))))
	}
	return out
}

func FormatMatches(pattern, url string, matches *j.Array) string {
	if matches.Len() == 0 {
		return "No matching `" + pattern + "` found on " + url + "."
	}
	var buf strings.Builder
	noun := "match"
	if matches.Len() > 1 {
		noun = "matches"
	}
	fmt.Fprintf(&buf, "%d %s for pattern: `%s`", matches.Len(), noun, pattern)
	for i, v := range matches.All() {
		m := object(v)
		fmt.Fprintf(&buf, "\n\nMatch %d:\n\"...%s[%s]%s...\"", i+1, stringField(m, "before"), stringField(m, "matched"), stringField(m, "after"))
	}
	return buf.String()
}
