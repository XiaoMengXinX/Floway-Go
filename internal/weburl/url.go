// Package weburl parses and serializes URLs as JavaScript's URL class does
// (WHATWG URL Standard), which differs from net/url in what it accepts and in
// how it normalizes.
package weburl

import (
	"slices"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// URL is a parsed, normalized URL. The methods named after properties of the
// JavaScript class return what those properties return.
type URL struct {
	scheme             string
	username, password string
	host               *string // nil if the URL has no authority
	port               string  // "" if absent or the default of the scheme
	path               []string
	opaquePath         *string // set instead of path, as in mailto:a@b
	query, fragment    *string
}

var stripTabsAndNewlines = strings.NewReplacer("\t", "", "\n", "", "\r", "")

var defaultPorts = map[string]string{"http": "80", "https": "443", "ws": "80", "wss": "443", "ftp": "21", "file": ""}

func isSpecial(scheme string) bool {
	_, ok := defaultPorts[scheme]
	return ok
}

// Parse is new URL(input) without a base. Failures are the TypeError
// "Invalid URL".
func Parse(input string) (*URL, error) { return parse(input, nil) }

// Resolve is new URL(ref, u). It fails like [Parse].
func (u *URL) Resolve(ref string) (*URL, error) { return parse(ref, u) }

func parse(input string, base *URL) (*URL, error) {
	u := &URL{}
	if !u.parse(input, base) {
		return nil, jsonx.TypeErrorf("Invalid URL")
	}
	return u, nil
}

// parse is the basic URL parser of the standard. Instead of running its state
// machine it cuts the input at the delimiters that end its states.
func (u *URL) parse(input string, base *URL) bool {
	input = strings.TrimFunc(jsonx.ToWellFormed(input), func(r rune) bool { return r <= ' ' })
	input = stripTabsAndNewlines.Replace(input)
	rest, fragment, hasFragment := strings.Cut(input, "#")
	rest, query, hasQuery := strings.Cut(rest, "?")

	if scheme, after, found := strings.Cut(rest, ":"); found && isScheme(scheme) {
		u.scheme, rest = strings.ToLower(scheme), after
		// With the scheme of the base, a special URL can still be relative.
		if base != nil && (base.scheme != u.scheme || !isSpecial(u.scheme)) {
			base = nil
		}
	} else if base == nil || base.opaquePath != nil && (rest != "" || hasQuery || !hasFragment) {
		return false
	} else {
		u.scheme = base.scheme
	}

	if isSpecial(u.scheme) {
		rest = strings.ReplaceAll(rest, `\`, "/")
	}
	if !u.parseHierarchy(rest, base, hasQuery) {
		return false
	}
	if hasQuery {
		u.setQuery(query)
	}
	if hasFragment {
		encoded := percentEncode(fragment, fragmentSet)
		u.fragment = &encoded
	}
	return true
}

// parseHierarchy parses what lies between scheme and query, in which backslashes
// of special URLs have become slashes. base, if any, is what it is relative to.
func (u *URL) parseHierarchy(rest string, base *URL, hasQuery bool) bool {
	special := isSpecial(u.scheme)
	switch {
	case u.scheme == "file" && strings.HasPrefix(rest, "//"):
		return u.parseFileHost(rest[2:])
	case u.scheme == "file" && base == nil:
		u.host = new(string)
		u.parsePath(rest)
	case special && (base == nil || strings.HasPrefix(rest, "//")):
		return u.parseAuthority(strings.TrimLeft(rest, "/"))
	case strings.HasPrefix(rest, "//"):
		return u.parseAuthority(rest[2:])
	case base != nil:
		u.inherit(base, rest, hasQuery)
	case strings.HasPrefix(rest, "/"):
		u.parsePath(rest)
	default:
		// Only a space at the very end could be lost by parsing the result again.
		opaque := percentEncode(rest, controlSet)
		if strings.HasSuffix(opaque, " ") {
			opaque = opaque[:len(opaque)-1] + "%20"
		}
		u.opaquePath = &opaque
	}
	return true
}

// inherit takes from base what the relative reference rest leaves out.
func (u *URL) inherit(base *URL, rest string, hasQuery bool) {
	u.username, u.password, u.host, u.port = base.username, base.password, base.host, base.port
	first, _, _ := strings.Cut(strings.TrimPrefix(rest, "/"), "/")
	onDrive := u.scheme == "file" && isDriveLetter(first)
	switch {
	case strings.HasPrefix(rest, "/"):
		if u.scheme == "file" && !onDrive && len(base.path) > 0 && isDriveLetter(base.path[0]) {
			u.path = []string{base.path[0]}
		}
		u.parsePath(rest)
	case rest != "":
		if !onDrive {
			u.path = slices.Clone(base.path)
			u.shortenPath()
		}
		u.parsePath(rest)
	default:
		u.path, u.opaquePath = base.path, base.opaquePath
		if !hasQuery {
			u.query = base.query
		}
	}
}

func isScheme(s string) bool {
	for i := range len(s) {
		c := s[i] | 0x20
		letter := c >= 'a' && c <= 'z'
		if !letter && (i == 0 || !isDigit(s[i]) && s[i] != '+' && s[i] != '-' && s[i] != '.') {
			return false
		}
	}
	return s != ""
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// cutPath splits text at its first slash, which stays with the path.
func cutPath(text string) (authority, path string) {
	if slash := strings.IndexByte(text, '/'); slash >= 0 {
		return text[:slash], text[slash:]
	}
	return text, ""
}

// parseAuthority parses an authority and the path after it.
func (u *URL) parseAuthority(text string) bool {
	authority, path := cutPath(text)
	hostPort := authority
	at := strings.LastIndexByte(authority, '@')
	if at >= 0 {
		username, password, _ := strings.Cut(authority[:at], ":")
		u.username, u.password = percentEncode(username, userinfoSet), percentEncode(password, userinfoSet)
		hostPort = authority[at+1:]
	}
	host, port, _ := splitHostPort(hostPort)
	if host == "" && (hostPort != "" || at >= 0 || isSpecial(u.scheme)) {
		return false
	}
	parsed, ok := parseHost(host, isSpecial(u.scheme))
	if !ok {
		return false
	}
	u.host = &parsed
	u.parsePath(path)
	return u.parsePort(port)
}

func (u *URL) parsePort(port string) bool {
	if port == "" {
		return true
	}
	if strings.Trim(port, "0123456789") != "" {
		return false
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return false
	}
	u.port = strconv.FormatUint(number, 10)
	if u.port == defaultPorts[u.scheme] {
		u.port = ""
	}
	return true
}

// parseFileHost parses the host of a file URL and the path after it. A drive
// letter in place of the host belongs to the path.
func (u *URL) parseFileHost(text string) bool {
	host, path := cutPath(text)
	switch {
	case isDriveLetter(host):
		host, path = "", text
	case host != "":
		var ok bool
		if host, ok = parseHost(host, true); !ok {
			return false
		}
		if host == "localhost" {
			host = ""
		}
	}
	u.host = &host
	u.parsePath(path)
	return true
}

// parsePath appends the path in text without query and fragment, in which
// backslashes of special URLs have become slashes.
func (u *URL) parsePath(text string) {
	if text == "" && !isSpecial(u.scheme) {
		return
	}
	segments := strings.Split(strings.TrimPrefix(text, "/"), "/")
	for i, segment := range segments {
		last := i == len(segments)-1
		switch strings.ReplaceAll(strings.ToLower(segment), "%2e", ".") {
		case "..":
			u.shortenPath()
			if last {
				u.path = append(u.path, "")
			}
		case ".":
			if last {
				u.path = append(u.path, "")
			}
		default:
			if u.scheme == "file" && len(u.path) == 0 && isDriveLetter(segment) {
				segment = segment[:1] + ":"
			}
			u.path = append(u.path, percentEncode(segment, pathSet))
		}
	}
}

// shortenPath drops the last segment, unless it is the drive of a file URL.
func (u *URL) shortenPath() {
	if n := len(u.path); n > 0 && !(u.scheme == "file" && n == 1 && isDriveLetter(u.path[0])) {
		u.path = u.path[:n-1]
	}
}

func isDriveLetter(s string) bool {
	return len(s) == 2 && s[0]|0x20 >= 'a' && s[0]|0x20 <= 'z' && (s[1] == ':' || s[1] == '|')
}

// Protocol returns the scheme with a colon.
func (u *URL) Protocol() string { return u.scheme + ":" }

// Username returns the percent-encoded user name.
func (u *URL) Username() string { return u.username }

// Password returns the percent-encoded password.
func (u *URL) Password() string { return u.password }

// Hostname returns the host without port. IPv6 addresses are in brackets.
func (u *URL) Hostname() string {
	if u.host == nil {
		return ""
	}
	return *u.host
}

// Port returns the port, or "" if it is the default of the scheme.
func (u *URL) Port() string { return u.port }

// Host returns the host name with the port, if that is not the default.
func (u *URL) Host() string {
	if u.port == "" {
		return u.Hostname()
	}
	return u.Hostname() + ":" + u.port
}

// Origin returns the origin of http, https, ws, wss and ftp URLs, and that of the
// http or https URL inside a blob URL. It is "null" for others.
func (u *URL) Origin() string {
	switch u.scheme {
	case "http", "https", "ws", "wss", "ftp":
		return u.scheme + "://" + u.Host()
	case "blob":
		if inner, err := Parse(u.Pathname()); err == nil && (inner.scheme == "http" || inner.scheme == "https") {
			return inner.Origin()
		}
	}
	return "null"
}

// Pathname returns the percent-encoded path.
func (u *URL) Pathname() string {
	if u.opaquePath != nil {
		return *u.opaquePath
	}
	if len(u.path) == 0 {
		return ""
	}
	return "/" + strings.Join(u.path, "/")
}

// Search returns the query with its question mark, or "" if it is empty.
func (u *URL) Search() string { return prefixed("?", u.query) }

// Hash returns the fragment with its number sign, or "" if it is empty.
func (u *URL) Hash() string { return prefixed("#", u.fragment) }

func prefixed(prefix string, text *string) string {
	if text == nil || *text == "" {
		return ""
	}
	return prefix + *text
}

// String returns the serialized URL, the href property.
func (u *URL) String() string {
	var b strings.Builder
	b.WriteString(u.scheme + ":")
	if u.host != nil {
		b.WriteString("//" + u.username)
		if u.password != "" {
			b.WriteString(":" + u.password)
		}
		if u.username != "" || u.password != "" {
			b.WriteByte('@')
		}
		b.WriteString(u.Host())
	} else if len(u.path) > 1 && u.path[0] == "" {
		b.WriteString("/.") // keeps the path from being read as an authority
	}
	b.WriteString(u.Pathname())
	if u.query != nil {
		b.WriteString("?" + *u.query)
	}
	if u.fragment != nil {
		b.WriteString("#" + *u.fragment)
	}
	return b.String()
}
