package websearch

import (
	"slices"
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

type domainRule struct{ host, path string }

func normalizePath(path string) string {
	var out strings.Builder
	const hex = "0123456789ABCDEF"
	digit := func(b byte) int { return strings.IndexByte(hex, byte(strings.ToUpper(string(b))[0])) }
	for i := 0; i < len(path); i++ {
		b := path[i]
		escaped := false
		if b == '%' && i+2 < len(path) {
			hi, lo := digit(path[i+1]), digit(path[i+2])
			if hi >= 0 && lo >= 0 {
				b = byte(hi*16 + lo)
				i += 2
				escaped = true
			}
		}
		unreserved := b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.ContainsRune("_.~-", rune(b))
		if escaped && !unreserved || b <= 0x20 || b >= 0x7f {
			out.WriteByte('%')
			out.WriteByte(hex[b>>4])
			out.WriteByte(hex[b&15])
		} else {
			out.WriteByte(b)
		}
	}
	return out.String()
}

func parseDomainRules(entries []string) []domainRule {
	if entries == nil {
		return nil
	}
	rules := make([]domainRule, 0, len(entries))
	for _, entry := range entries {
		host, path, hasPath := strings.Cut(j.Trim(entry), "/")
		host, ok := NormalizeDomainEntry(host)
		if !ok {
			continue
		}
		if hasPath {
			path = normalizePath("/" + path)
			if strings.ReplaceAll(path, "*", "") == "/" {
				path = ""
			}
		}
		rule := domainRule{host, path}
		if !slices.Contains(rules, rule) {
			rules = append(rules, rule)
		}
	}
	return rules
}
func domainHints(rules []domainRule, wholeOnly bool) []string {
	if rules == nil {
		return nil
	}
	out := make([]string, 0, len(rules))
	for _, rule := range rules {
		if (!wholeOnly || rule.path == "") && !slices.Contains(out, rule.host) {
			out = append(out, rule.host)
		}
	}
	return out
}
func hostWithin(host, domain string) bool {
	return host == domain || strings.HasSuffix(host, "."+domain)
}
func pathBoundary(path string, end int) bool {
	return end == len(path) || path[end] == '/' || end > 0 && path[end-1] == '/'
}
func pathAllowed(path, rule string) bool {
	if rule == "" {
		return true
	}
	parts := strings.Split(rule, "*")
	if !strings.HasPrefix(path, parts[0]) {
		return false
	}
	offset := len(parts[0])
	if len(parts) == 1 {
		return pathBoundary(path, offset)
	}
	for _, part := range parts[1 : len(parts)-1] {
		index := strings.Index(path[offset:], part)
		if index < 0 {
			return false
		}
		offset += index + len(part)
	}
	last := parts[len(parts)-1]
	if last == "" {
		return true
	}
	for offset <= len(path) {
		index := strings.Index(path[offset:], last)
		if index < 0 {
			break
		}
		start := offset + index
		if pathBoundary(path, start+len(last)) {
			return true
		}
		offset = start + 1
	}
	return false
}

type domainScope struct {
	allowed, blocked []domainRule
	query            []string
}

func readDomainScope(filters *j.Object, query []string) domainScope {
	return domainScope{
		allowed: parseDomainRules(stringsOf(array(filters.Field("allowedDomains")))),
		blocked: parseDomainRules(stringsOf(array(filters.Field("blockedDomains")))),
		query:   NormalizeDomainList(query),
	}
}
func (s domainScope) restricted() bool {
	return s.allowed != nil || s.query != nil || len(s.blocked) > 0
}
func (s domainScope) allows(raw string, destination j.Value) bool {
	u, err := weburl.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	if host == "" {
		return false
	}
	pathname := normalizePath(u.Pathname())
	match := func(rule domainRule) bool { return hostWithin(host, rule.host) && pathAllowed(pathname, rule.path) }
	for _, rule := range s.blocked {
		if match(rule) {
			return false
		}
	}
	if destination != j.Undefined {
		dest, ok := destination.(string)
		if !ok || dest == "" {
			return false
		}
		if s.query != nil && !matchesAnyDomain(dest, s.query) {
			return false
		}
		for _, rule := range s.blocked {
			if hostWithin(dest, rule.host) {
				return false
			}
		}
		if s.allowed == nil {
			return true
		}
		for _, rule := range s.allowed {
			if rule.path == "" && hostWithin(dest, rule.host) {
				return true
			}
		}
		return false
	}
	if s.query != nil && !matchesAnyDomain(host, s.query) {
		return false
	}
	if s.allowed == nil {
		return true
	}
	for _, rule := range s.allowed {
		if match(rule) {
			return true
		}
	}
	return false
}
