package shared_test

import (
	"errors"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func TestBase64DataURLWireValues(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mime, data jsonx.Value
		want       string
	}{
		{"image/png", jsonx.NewObject(), "data:image/png;base64,[object Object]"},
		{"image/png", jsonx.Int(1), "data:image/png;base64,1"},
		{"image/png", false, "data:image/png;base64,false"},
		{"image/png", nil, "data:image/png;base64,null"},
		{"image/png", jsonx.Undefined, "data:image/png;base64,undefined"},
		{nil, "a", "data:null;base64,a"},
		{jsonx.Int(0), "a", "data:0;base64,a"},
		{false, "a", "data:false;base64,a"},
		{jsonx.NewObject(), "a", "data:[object Object];base64,a"},
		{jsonx.NewArray(nil), "a", "data:;base64,a"},
	} {
		got, err := shared.ToBase64DataURL(tc.mime, tc.data)
		if err != nil || got != tc.want {
			t.Errorf("want %q, got %v, %v", tc.want, got, err)
		}
	}

	bad := jsonx.NewObject(jsonx.M("toString", jsonx.Int(1)))
	for _, pair := range [][2]jsonx.Value{{bad, "a"}, {"image/png", jsonx.NewArray(bad)}} {
		_, err := shared.ToBase64DataURL(pair[0], pair[1])
		if _, ok := errors.AsType[*jsonx.TypeError](err); !ok || err.Error() != "Cannot convert object to primitive value" {
			t.Errorf("conversion error = %v", err)
		}
	}
}

func TestURLSchemeJavaScriptLowercase(t *testing.T) {
	t.Parallel()
	if got := shared.URLScheme("\u0130:x"); got != "i\u0307" {
		t.Fatalf("got %q, want %q", got, "i\u0307")
	}
	surrogate := jsonx.FromUTF16([]uint16{0xD800, ':', 'x'})
	want := jsonx.FromUTF16([]uint16{0xD800})
	if got := shared.URLScheme(surrogate); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestParseDataURLNonStringInput(t *testing.T) {
	t.Parallel()
	_, err := shared.ParseDataURL(jsonx.Int(5))
	if _, ok := errors.AsType[*jsonx.TypeError](err); !ok || err.Error() != "url.slice is not a function" {
		t.Fatalf("got %T %v", err, err)
	}
	parsed, err := shared.ParseDataURL(jsonx.NewArray("data:x,y"))
	if err != nil {
		t.Fatal(err)
	}
	if parsed.MediaType != "x" || parsed.Data != "eQ==" {
		t.Fatalf("got %+v", parsed)
	}
}

func TestJavaScriptLowerCase(t *testing.T) {
	t.Parallel()
	lone := jsonx.FromUTF16([]uint16{0xD800}) + ":x"
	for _, tc := range []struct{ in, want string }{
		{"\u0130mage/png", "i\u0307mage/png"},
		{lone, lone},
		{"Audio/WAV", "audio/wav"},
	} {
		if got := shared.LowerCase(tc.in); got != tc.want {
			t.Errorf("LowerCase(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
