package weburl

import (
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// SetComponent applies a URL property setter. WHATWG setters retain the old
// component on invalid input, unlike parsing a new href.
func (u *URL) SetComponent(key, value string) {
	value = jsonx.ToWellFormed(value)
	if key != "username" && key != "password" {
		value = stripTabsAndNewlines.Replace(value)
	}
	switch key {
	case "protocol":
		scheme, _, _ := strings.Cut(strings.ToLower(value), ":")
		if !isScheme(scheme) || isSpecial(scheme) != isSpecial(u.scheme) {
			return
		}
		if scheme == "file" && (u.username != "" || u.password != "" || u.port != "") || u.scheme == "file" && u.Hostname() == "" {
			return
		}
		u.scheme = scheme
		if u.port == defaultPorts[scheme] {
			u.port = ""
		}
	case "username", "password", "port":
		if u.Hostname() == "" || u.scheme == "file" {
			return
		}
		switch key {
		case "username":
			u.username = percentEncode(value, userinfoSet)
		case "password":
			u.password = percentEncode(value, userinfoSet)
		case "port":
			if value == "" {
				u.port = ""
			} else {
				u.setPortPrefix(value)
			}
		}
	case "host", "hostname":
		if u.opaquePath != nil {
			return
		}
		if isSpecial(u.scheme) {
			value = strings.ReplaceAll(value, "\\", "/")
		}
		if i := strings.IndexAny(value, "/?#"); i >= 0 {
			value = value[:i]
		}
		host, port, hasPort := splitHostPort(value)
		if hasPort && (key == "hostname" || u.scheme == "file") {
			return
		}
		if host == "" && (hasPort || isSpecial(u.scheme) && u.scheme != "file" || u.port != "" || u.username != "" || u.password != "") {
			return
		}
		name, ok := parseHost(host, isSpecial(u.scheme))
		if !ok {
			return
		}
		if u.scheme == "file" && name == "localhost" {
			name = ""
		}
		u.host = &name
		if hasPort {
			u.setPortPrefix(port)
		}
	case "pathname":
		if u.opaquePath != nil {
			return
		}
		if isSpecial(u.scheme) {
			value = strings.ReplaceAll(value, "\\", "/")
		}
		u.path = nil
		u.parsePath(value)
	case "search":
		u.query = nil
		if value != "" {
			u.setQuery(strings.TrimPrefix(value, "?"))
		}
	case "hash":
		u.fragment = nil
		if value != "" {
			fragment := percentEncode(strings.TrimPrefix(value, "#"), fragmentSet)
			u.fragment = &fragment
		}
	}
}

func (u *URL) setPortPrefix(value string) {
	n := 0
	for n < len(value) && isDigit(value[n]) {
		n++
	}
	if n > 0 {
		u.parsePort(value[:n])
	}
}

func splitHostPort(value string) (string, string, bool) {
	start := strings.LastIndexByte(value, ']') + 1
	if i := strings.IndexByte(value[start:], ':'); i >= 0 {
		return value[:start+i], value[start+i+1:], true
	}
	return value, "", false
}

func (u *URL) setQuery(value string) {
	set := querySet
	if isSpecial(u.scheme) {
		set = specialQuerySet
	}
	encoded := percentEncode(value, set)
	u.query = &encoded
}
