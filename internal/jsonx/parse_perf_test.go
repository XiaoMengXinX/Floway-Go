package jsonx_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func BenchmarkParseString(b *testing.B) {
	benchmarkParseText(b, `"`+strings.Repeat("abcd", 1<<18)+`"`)
}

func BenchmarkParseEscapedString(b *testing.B) {
	benchmarkParseText(b, `"heading\n`+strings.Repeat("abcd", 1<<18)+`"`)
}

func BenchmarkParseSSE(b *testing.B) {
	benchmarkParseText(b, `{"id":"chatcmpl-123","object":"chat.completion.chunk","created":1700000000,"model":"m","choices":[{"index":0,"delta":{"content":"你好"},"finish_reason":null}]}`)
}

func benchmarkParseText(b *testing.B, text string) {
	b.SetBytes(int64(len(text)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := jsonx.Parse(text); err != nil {
			b.Fatal(err)
		}
	}
}

func TestParseStringWordBoundaries(t *testing.T) {
	for offset := range 8 {
		prefix := "😀中文" + strings.Repeat(" ", offset)
		text := `["` + prefix + `","` + prefix + `\ud83d\ude00\ud80001234567"]`
		value, err := jsonx.Parse(text)
		if err != nil {
			t.Fatal(err)
		}
		array := value.(*jsonx.Array)
		if array.At(0) != prefix || array.At(1) != prefix+"😀\xed\xa0\x8001234567" {
			t.Errorf("offset %d: got %q", offset, array.Items())
		}
		pos := 1 + jsonx.UTF16Len(prefix)
		want := fmt.Sprintf("Bad control character in string literal in JSON at position %d (line 1 column %d)", pos, pos+1)
		for c := range 0x20 {
			_, err := jsonx.Parse(`"` + prefix + string(rune(c)) + `01234567"`)
			if err == nil || err.Error() != want {
				t.Fatalf("offset %d, byte %x: got %v, want %s", offset, c, err, want)
			}
		}
	}
}

func TestParseEscapedStringTail(t *testing.T) {
	tail := strings.Repeat("一行文本", 256)
	for _, tc := range []struct{ input, want string }{
		{`"a\n` + tail + `"`, "a\n" + tail},
		{`"\ud83d` + "\xed\xb8\x80" + tail + `"`, "😀" + tail},
		{`"\ud83d` + tail + `"`, "\xed\xa0\xbd" + tail},
	} {
		got, err := jsonx.Parse(tc.input)
		if err != nil || got != tc.want {
			t.Fatalf("escaped string with %d-byte tail: got %q, %v", len(tail), got, err)
		}
	}
}
