package jsonx

import (
	"strconv"
	"strings"
	"testing"
)

func BenchmarkEncodePayload(b *testing.B) {
	for _, tc := range []struct {
		name  string
		value Value
	}{
		{"SSE", NewObject(
			M("id", "chatcmpl-123"),
			M("object", "chat.completion.chunk"),
			M("choices", NewArray(NewObject(
				M("index", Int(0)),
				M("delta", NewObject(M("content", "hello"))),
				M("finish_reason", nil),
			))),
		)},
		{"Plain", strings.Repeat("abcdefgh", 1<<17)},
		{"Text", NewObject(M("text", strings.Repeat("数据🌍", 1<<16)))},
		{"Escapes", strings.Repeat("line of text\n", 1<<16)},
		{"Sparse", "heading\n" + strings.Repeat("abcd", 1<<18)},
		{"Dense", strings.Repeat("\n", 2000)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := Encode(tc.value); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkAppendEscaped(b *testing.B) {
	s := strings.Repeat("abcdefgh", 1<<17)
	buf := make([]byte, 0, len(s))
	b.ReportAllocs()
	for b.Loop() {
		buf = AppendEscaped(buf[:0], s)
	}
}

func TestEscapedWordBoundaries(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"\x00", `\u0000`},
		{"\x1f", `\u001f`},
		{"\n", `\n`},
		{`"`, `\"`},
		{`\`, `\\`},
		{"\xed\xa0\x80", `\ud800`},
		{"\xed\xbf\xbf", `\udfff`},
		{"한", "한"},
	} {
		for i := 0; i < 8; i++ {
			prefix := "文🚀 " + strings.Repeat("a", i)
			s := prefix + tc.input + "abcdefgh"
			want := prefix + tc.want + "abcdefgh"
			if string(AppendEscaped(nil, s)) != want || string(AppendEscaped(nil, []byte(s))) != want || EscapedLen(s) != int64(len(want)) {
				t.Fatalf("escape %q: got %q (length %d), want %q", s, AppendEscaped(nil, s), EscapedLen(s), want)
			}
		}
	}
}

func BenchmarkJSONMessageRoundTrip(b *testing.B) {
	for _, n := range []int{4, 1024} {
		messages := NewArray()
		for range n {
			messages.Append(NewObject(M("role", "user"), M("content", strings.Repeat("Hello, world! ", 70))))
		}
		data, err := Encode(NewObject(M("messages", messages), M("stream", true)))
		if err != nil {
			b.Fatal(err)
		}
		input := string(data)
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			b.SetBytes(int64(len(input)))
			b.ReportAllocs()
			for b.Loop() {
				v, err := Parse(input)
				if err != nil {
					b.Fatal(err)
				}
				if out, err := Encode(v); err != nil || len(out) != len(input) {
					b.Fatalf("encoded %d bytes: %v", len(out), err)
				}
			}
		})
	}
}

func TestEscapeAfterLiteralRun(t *testing.T) {
	for offset := range 8 {
		run := strings.Repeat("中文ab", 40) + strings.Repeat("x", offset)
		input := "\n" + run + "\"\t\\" + run + "\xed\xa0\x80\x1f" + run + "\n"
		want := `\n` + run + `\"\t\\` + run + `\ud800\u001f` + run + `\n`
		if string(AppendEscaped(nil, input)) != want || string(AppendEscaped(nil, []byte(input))) != want || EscapedLen(input) != int64(len(want)) {
			t.Fatalf("offset %d: incorrect escaping after a literal run", offset)
		}
	}
}
