package httpx

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestToResponseValidatesWebHeaders(t *testing.T) {
	t.Parallel()
	toResponse := func(lines ...HeaderLine) (*Response, error) {
		raw := &RawResponse{Status: 200, Lines: lines, Body: io.NopCloser(strings.NewReader(""))}
		return raw.ToResponse(nil)
	}
	for _, tc := range []struct{ name, value, want string }{
		{"space in name", "a b", `Headers.append: "a b" is an invalid header name.`},
		{"colon in name", "a:b", `Headers.append: "a:b" is an invalid header name.`},
		{"empty name", "", `Headers.append: "" is an invalid header name.`},
		{"nul in value", "a\x00b", `Headers.append: "a` + "\x00" + `b" is an invalid header value.`},
		{"crlf in value", "a\r\nb", `Headers.append: "a` + "\r\n" + `b" is an invalid header value.`},
	} {
		name := "X"
		if strings.Contains(tc.name, "name") {
			name = tc.value
		}
		_, err := toResponse(HeaderLine{name, tc.value})
		var typeErr *jsonx.TypeError
		if !errors.As(err, &typeErr) || typeErr.Message != tc.want {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
	response, err := toResponse(HeaderLine{"X-Test", " \tcafé\t "})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := response.Headers.Get("x-test"); got != "café" {
		t.Errorf("value = %q, want \"café\"", got)
	}
}
