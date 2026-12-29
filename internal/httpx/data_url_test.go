package httpx

import (
	"io"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

func TestDataURLResponse(t *testing.T) {
	cases := []struct {
		url, contentType, body string
	}{
		{"data:,hello", "text/plain;charset=US-ASCII", "hello"},
		{"data:,a%zz", "text/plain;charset=US-ASCII", "a%zz"},
		{"data:TEXT/PLAIN;CharSet=UTF-8,A", "text/plain;charset=UTF-8", "A"},
		{"data:bogus,a", "text/plain;charset=US-ASCII", "a"},
		{"data:text/plain; base64,YQ==", "text/plain", "a"},
		{"data:;base64,YQ==", "text/plain;charset=US-ASCII", "a"},
		{"data:,a#frag", "text/plain;charset=US-ASCII", "a"},
		{`data:text/plain;charset="utf-8";x="a b",hi`, `text/plain;charset=utf-8;x="a b"`, "hi"},
	}
	for _, c := range cases {
		u, err := weburl.Parse(c.url)
		if err != nil {
			t.Fatalf("%s: %v", c.url, err)
		}
		r, err := DataURLResponse(u)
		if err != nil {
			t.Fatalf("%s: %v", c.url, err)
		}
		if got, _ := r.Headers.Get("content-type"); got != c.contentType {
			t.Errorf("%s: content-type = %q, want %q", c.url, got, c.contentType)
		}
		data, err := io.ReadAll(r.Body)
		if err != nil || string(data) != c.body {
			t.Errorf("%s: body = %q, %v", c.url, data, err)
		}
		if r.URL != "data:"+u.Pathname()+u.Search() {
			t.Errorf("%s: URL = %q", c.url, r.URL)
		}
	}
	u, _ := weburl.Parse("data:no-comma")
	if _, err := DataURLResponse(u); err == nil || err.Error() != "fetch failed" || err.(*FetchError).Cause.Error() != "failed to fetch the data URL" {
		t.Fatalf("invalid data URL error = %#v", err)
	}
}
