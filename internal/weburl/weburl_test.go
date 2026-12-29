package weburl_test

import (
	"errors"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

// invalid marks URLs that cannot be parsed.
const invalid = ""

func href(t *testing.T, u *weburl.URL, err error) string {
	t.Helper()
	if err != nil {
		var typeError *jsonx.TypeError
		if !errors.As(err, &typeError) || err.Error() != "Invalid URL" {
			t.Errorf("got error %#v", err)
		}
		return invalid
	}
	return u.String()
}

func TestParse(t *testing.T) {
	t.Parallel()
	for name, cases := range map[string][][2]string{
		"special schemes": {
			{"http://a.com", "http://a.com/"},
			{"HTTPS://A.com/B", "https://a.com/B"},
			{"http:a.com", "http://a.com/"},
			{"https:////a.com//b", "https://a.com//b"},
			{`http:\\a.com\b\..\c?\d#\e`, `http://a.com/c?\d#\e`},
			{"ftp://a.com:21/x", "ftp://a.com/x"},
			{"wss://a.com:443", "wss://a.com/"},
			{"http://a.com:443", "http://a.com:443/"},
			{"http://", invalid},
			{"http:///", invalid},
			{"http://u@/x", invalid},
			{"a.com", invalid},
			{"1http://a.com", invalid},
			{"", invalid},
		},
		"other schemes": {
			{"mailto:a@b.c", "mailto:a@b.c"},
			{"data:text/plain,a b ", "data:text/plain,a b"},
			{"foo://", "foo://"},
			{"foo://H/a/../b", "foo://H/b"},
			{"foo:/a/./b", "foo:/a/b"},
			{"foo:/..//a", "foo:/.//a"},
			{"foo://a b/", invalid},
			{"foo://é/é", "foo://%C3%A9/%C3%A9"},
			{`foo:\a`, `foo:\a`},
		},
		"file": {
			{"file:///a/b", "file:///a/b"},
			{"file:a", "file:///a"},
			{"file://localhost/a", "file:///a"},
			{"file://H/a", "file://h/a"},
			{"file:///C|/../a", "file:///C:/a"},
			{"file://c:/a", "file:///c:/a"},
		},
		"white space": {
			{"\x00 http://a.com/ \x1f", "http://a.com/"},
			{"ht\ttp://a\n.c\rom/", "http://a.com/"},
			{"http://a.com/\u00A0", "http://a.com/%C2%A0"},
			{"http://a b/", invalid},
		},
		"port": {
			{"http://a:", "http://a/"},
			{"http://a:00080", "http://a/"},
			{"http://a:0", "http://a:0/"},
			{"http://a:65535", "http://a:65535/"},
			{"http://a:65536", invalid},
			{"http://a:99999999999999999999", invalid},
			{"http://a:-1", invalid},
			{"http://a:8x", invalid},
		},
		"userinfo": {
			{"http://u:p@a", "http://u:p@a/"},
			{"http://u:@a", "http://u@a/"},
			{"http://:p@a", "http://:p@a/"},
			{"http://@a", "http://a/"},
			{"http://a@b:c:d@h", "http://a%40b:c%3Ad@h/"},
			{"http://é/x@a", "http://xn--9ca/x@a"},
		},
		"domains": {
			{"http://EXAMPLE.com.", "http://example.com./"},
			{"http://a..b", "http://a..b/"},
			{"http://a_b-", "http://a_b-/"},
			{"http://münchen.DE", "http://xn--mnchen-3ya.de/"},
			{"http://faß.de", "http://xn--fa-hia.de/"},
			{"http://日本語。jp", "http://xn--wgv71a119e.jp/"},
			{"http://ＡＢ．com", "http://ab.com/"},
			{"http://%65x%C3%A9.com", "http://xn--ex-cja.com/"},
			{"http://☕.example", "http://xn--53h.example/"},
			{"http://a\u00ADb", "http://ab/"},
			{"http://\u00AD", invalid},
			{"http://XN--MNCHEN-3YA.de", "http://xn--mnchen-3ya.de/"},
			{"http://xn--a", "http://xn--a/"}, // ASCII hosts are not validated
			{"http://xn--a.é", invalid},
			{"http://a\u200Db", invalid},
			{"http://aא", invalid}, // mixed direction
			{"http://a%00b", invalid},
			{"http://a%25b", invalid},
			{"http://a%zzb", invalid},
			{"http://a%2Fb", invalid},
			{"http://a|b", invalid},
			{"http://a^b", invalid},
			{"http://a<b", invalid},
			{"http://%FF", invalid},
		},
		"Unicode 18": {
			{"http://a\u0558b.com", "http://xn--ab-vcd.com/"},
			{"http://a\u058Bb.com", "http://xn--ab-7cd.com/"},
			{"http://a\u209Db.com", "http://awb.com/"},
			{"http://a\u2135b.com", invalid}, // maps to a Hebrew letter
			{"http://a\u2138b.com", invalid},
		},
		"normalization": {
			{"http://e\u0301", "http://xn--9ca/"},
			{"http://a\u0323\u0307", "http://xn--rsa542l/"},
			{"http://a\u0307\u0323", "http://xn--rsa542l/"},
			{"http://\u1112\u1161\u11AB", "http://xn--6q8b/"},
			{"http://\u0915\u093C", "http://xn--11b2f/"}, // excluded from composition
			{"http://\u0958", "http://xn--11b2f/"},
		},
		"labels": {
			{"http://\u0301a", invalid},
			{"http://-é--", "http://xn------bma/"},
			{"http://é.\u3002", "http://xn--9ca../"},
			{"http://xn--9ca.é", "http://xn--9ca.xn--9ca/"},
			{"http://xn--.é", invalid},
			{"http://xn--a-.é", invalid},
			{"http://xn---w3d.é", invalid},
			{"http://xn--é", invalid},
			{"http://xn--xn---epa.é", invalid}, // decodes to xn--é
		},
		"joiners": {
			{"http://\u0915\u094D\u200D", "http://xn--11b6iy14e/"},
			{"http://\u0628\u200C\u0628", "http://xn--ngba799q/"},
			{"http://\u0628\u064B\u200C\u0628", "http://xn--ngba8ho06i/"},
			{"http://\u0628\u200D\u0628", invalid},
			{"http://\u0628\u200Ca", invalid},
		},
		"bidirectional": {
			{"http://א1", "http://xn--1-zhc/"},
			{"http://א\u0301.a", "http://xn--lsa15l.a/"},
			{"http://א\u0661", "http://xn--4db40a/"},
			{"http://א1\u0661", invalid},
			{"http://1.א", invalid},
			{"http://a-.א", invalid},
			{"http://a.b.א", "http://a.b.xn--4db/"},
		},
		"IPv4": {
			{"http://127.1", "http://127.0.0.1/"},
			{"http://127.0.0.1.", "http://127.0.0.1/"},
			{"http://0x7F.0.0.01", "http://127.0.0.1/"},
			{"http://017700000001", "http://127.0.0.1/"},
			{"http://2130706433", "http://127.0.0.1/"},
			{"http://１２７.0.0.1", "http://127.0.0.1/"},
			{"http://%31%32%37.1", "http://127.0.0.1/"},
			{"http://1.2.0xffff", "http://1.2.255.255/"},
			{"http://0x", "http://0.0.0.0/"},
			{"http://4294967295", "http://255.255.255.255/"},
			{"http://4294967296", invalid},
			{"http://99999999999999999999999", invalid},
			{"http://256.1", invalid},
			{"http://1.2.3.256", invalid},
			{"http://1.2.3.4.5", invalid},
			{"http://1..2", invalid},
			{"http://09", invalid},
			{"http://a.1", invalid},
			{"http://a.0x1", invalid},
			{"http://a.0x1g", "http://a.0x1g/"},
			{"http://1.a", "http://1.a/"},
			{"foo://127.1", "foo://127.1"},
		},
		"IPv6": {
			{"http://[::1]:80/", "http://[::1]/"},
			{"http://[2001:DB8:0:0:1:0:0:1]", "http://[2001:db8::1:0:0:1]/"},
			{"http://[1:0:0:2:0:0:0:3]", "http://[1:0:0:2::3]/"},
			{"http://[1:0:2:3:4:5:6:7]", "http://[1:0:2:3:4:5:6:7]/"},
			{"http://[0:0:0:0:0:0:0:0]", "http://[::]/"},
			{"http://[::ffff:1.2.3.4]", "http://[::ffff:102:304]/"},
			{"foo://[::1]", "foo://[::1]"},
			{"http://[::1", invalid},
			{"http://[::1]a", invalid},
			{"http://[1:2]", invalid},
			{"http://[1::2::3]", invalid},
			{"http://[::1%25en0]", invalid},
			{"http://[::1.2.3]", invalid},
			{"http://[::01.2.3.4]", invalid},
			{"http://::1", invalid},
		},
		"path": {
			{"http://a/b/./c/../d", "http://a/b/d"},
			{"http://a/%2e%2E/b/%2E", "http://a/b/"},
			{"http://a/..", "http://a/"},
			{"http://a//b//..", "http://a//b/"},
			{"http://a/%2e%2e%2e", "http://a/%2e%2e%2e"},
			{"http://a/%7e%zz%", "http://a/%7e%zz%"},
		},
		"percent encoding": {
			{"http://a/ \"#", "http://a/%20%22#"},
			{"http://a/<>`{}^|'~[]", "http://a/%3C%3E%60%7B%7D%5E|'~[]"},
			{"http://a/?\"<>`{}^|'~ ", "http://a/?%22%3C%3E`{}^|%27~"},
			{"foo://a/?'", "foo://a/?'"},
			{"http://a/#\"<>`{}^|' x", "http://a/#%22%3C%3E%60{}^|'%20x"},
			{"http://\"<>`{}^|'[]=;@a/", "http://%22%3C%3E%60%7B%7D%5E%7C'%5B%5D%3D%3B@a/"},
			{"http://a/é\u007F\u0001?é#é", "http://a/%C3%A9%7F%01?%C3%A9#%C3%A9"},
			{"http://a/\xED\xA0\x80", "http://a/%EF%BF%BD"},
			{"http://a?#", "http://a/?#"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, c := range cases {
				u, err := weburl.Parse(c[0])
				got := href(t, u, err)
				if got != c[1] {
					t.Errorf("%q: got %q, want %q", c[0], got, c[1])
				}
				if got == invalid {
					continue
				}
				if again, err := weburl.Parse(got); href(t, again, err) != got {
					t.Errorf("%q: %q is not stable", c[0], got)
				}
			}
		})
	}
}

func TestResolve(t *testing.T) {
	t.Parallel()
	const base = "https://u:p@h:8/a/b?q#f"
	for _, c := range [][3]string{
		{base, "", "https://u:p@h:8/a/b?q"},
		{base, "#x", "https://u:p@h:8/a/b?q#x"},
		{base, "?x", "https://u:p@h:8/a/b?x"},
		{base, "c", "https://u:p@h:8/a/c"},
		{base, "c:d", "c:d"},
		{base, "./c:d", "https://u:p@h:8/a/c:d"},
		{base, ".", "https://u:p@h:8/a/"},
		{base, "../../../c/", "https://u:p@h:8/c/"},
		{base, "/c", "https://u:p@h:8/c"},
		{base, `\c`, "https://u:p@h:8/c"},
		{base, "//i/c", "https://i/c"},
		{base, `\\i\c`, "https://i/c"},
		{base, "///i/c", "https://i/c"},
		{base, "//", invalid},
		{base, "//[", invalid},
		{base, " \tc\n d ", "https://u:p@h:8/a/c%20d"},
		{base, "https:c", "https://u:p@h:8/a/c"},
		{base, "HTTPS:/c", "https://u:p@h:8/c"},
		{base, `https:\c`, "https://u:p@h:8/c"},
		{base, "https:?x", "https://u:p@h:8/a/b?x"},
		{base, "https://i", "https://i/"},
		{base, "http:c", "http://c/"},
		{base, "http:/c", "http://c/"},
		{base, "mailto:x", "mailto:x"},
		{base, "http://a b", invalid},
		{"http://h", "c", "http://h/c"},
		{"http://h//a//b", "..", "http://h//a/"},
		{"http://[::1]:9/x", "/y", "http://[::1]:9/y"},
		{"foo://host", "c", "foo://host/c"},
		{"foo://host", "", "foo://host"},
		{"foo://host", "?x", "foo://host?x"},
		{"foo://u:p@host:80/a/b?q", "//i", "foo://i"},
		{"foo://u:p@host:80/a/b?q", "/", "foo://u:p@host:80/"},
		{"foo://host/a/b", `\c`, `foo://host/a/\c`},
		{"foo://host/a/b", "foo:bar", "foo:bar"},
		{"foo://host/a/b", "../../..", "foo://host/"},
		{"foo:/a/b", "c", "foo:/a/c"},
		{"foo:/a/b", "..//c", "foo:/.//c"},
		{"mailto:a@b", "c", invalid},
		{"mailto:a@b", "", invalid},
		{"mailto:a@b", "?x#y", invalid},
		{"mailto:a@b?q#f", "#x", "mailto:a@b?q#x"},
		{"mailto:a@b", "http://c", "http://c/"},
		{"file:///c:/a/b", "/d", "file:///c:/d"},
		{"file:///c:/a/b", "d:/e", "d:/e"},
		{"file:///c:/a/b", "/d:/e", "file:///d:/e"},
		{"file:///c:/a/b", "d|/e", "file:///d:/e"},
		{"file:///c:/a/b", "../../..", "file:///c:/"},
		{"file:///c:/a/b", "//h/x", "file://h/x"},
		{"file:///c:/a/b?q", "", "file:///c:/a/b?q"},
		{"file:///c:/a/b?q", "?x", "file:///c:/a/b?x"},
		{"file://h/a/b", "/c", "file://h/c"},
		{"file://h/a/b", "file:c", "file://h/a/c"},
		{"file://h/a/b", `file:\\\c`, "file:///c"},
		{base, "file:c", "file:///c"},
	} {
		parsed, err := weburl.Parse(c[0])
		if err != nil {
			t.Fatal(err)
		}
		before := parsed.String()
		resolved, err := parsed.Resolve(c[1])
		if got := href(t, resolved, err); got != c[2] {
			t.Errorf("%q from %q: got %q, want %q", c[1], c[0], got, c[2])
		}
		if parsed.String() != before {
			t.Errorf("resolving %q changed the base to %q", c[1], parsed)
		}
	}
}

func TestProperties(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		url                                                                                string
		protocol, username, password, host, hostname, port, pathname, search, hash, origin string
	}{
		{"https://u:p@H.com:8443/a/b?q=1#f", "https:", "u", "p", "h.com:8443", "h.com", "8443", "/a/b", "?q=1", "#f", "https://h.com:8443"},
		{"http://h:80/?#", "http:", "", "", "h", "h", "", "/", "", "", "http://h"},
		{"ws://[::1]:9", "ws:", "", "", "[::1]:9", "[::1]", "9", "/", "", "", "ws://[::1]:9"},
		{"mailto:a@b?c", "mailto:", "", "", "", "", "", "a@b", "?c", "", "null"},
		{"foo://h", "foo:", "", "", "h", "h", "", "", "", "", "null"},
		{"file:///a", "file:", "", "", "", "", "", "/a", "", "", "null"},
		{"blob:https://example.com:8443/uuid", "blob:", "", "", "", "", "", "https://example.com:8443/uuid", "", "", "https://example.com:8443"},
		{"blob:http://user:pass@example.com/1", "blob:", "", "", "", "", "", "http://user:pass@example.com/1", "", "", "http://example.com"},
		{"blob:https://h:443/1?q", "blob:", "", "", "", "", "", "https://h:443/1", "?q", "", "https://h"},
		{"blob:ftp://h/1", "blob:", "", "", "", "", "", "ftp://h/1", "", "", "null"},
		{"blob:x", "blob:", "", "", "", "", "", "x", "", "", "null"},
	} {
		u, err := weburl.Parse(c.url)
		if err != nil {
			t.Fatal(err)
		}
		for _, property := range []struct{ name, got, want string }{
			{"protocol", u.Protocol(), c.protocol},
			{"username", u.Username(), c.username},
			{"password", u.Password(), c.password},
			{"host", u.Host(), c.host},
			{"hostname", u.Hostname(), c.hostname},
			{"port", u.Port(), c.port},
			{"pathname", u.Pathname(), c.pathname},
			{"search", u.Search(), c.search},
			{"hash", u.Hash(), c.hash},
			{"origin", u.Origin(), c.origin},
		} {
			if property.got != property.want {
				t.Errorf("%s: %s is %q, want %q", c.url, property.name, property.got, property.want)
			}
		}
	}
}
