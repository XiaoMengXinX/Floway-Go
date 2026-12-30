package jsonx_test

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func parseFeeds(t *testing.T, input string, size int, opts jsonx.SpillOptions) jsonx.Value {
	t.Helper()
	p := jsonx.NewSpillParser(t.Context(), opts)
	for len(input) > 0 {
		n := min(size, len(input))
		if err := p.Feed([]byte(input[:n])); err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		input = input[n:]
	}
	v, err := p.Finish()
	if err != nil {
		t.Fatalf("size %d: %v", size, err)
	}
	again, err := p.Finish()
	if err != nil || again != v {
		t.Fatalf("second finish: %v", err)
	}
	return v
}

func TestSpillParserTokens(t *testing.T) {
	for _, input := range []string{
		`{"__proto__":2,"9":1,"2":0,"x":[9007199254740993,-0,1.50,1e25,42,true,false,null,{},[]],"__proto__":1}`,
		`[0,-1,0.00001,-0.0e+12,1E-03,1e999,1e-999,1000000000000000100]`,
		" \r\n\ttrue ", "null", "-0", "42", "-12.34", "2E+5",
		`"\b\f\n\r\t\u0000\/\\\"\\\\\uD83D\uDE00\ud800\ud800\udc00\udfff"`,
	} {
		want, err := jsonx.Parse(input)
		if err != nil {
			t.Fatal(err)
		}
		for _, size := range []int{1, 2, 5, 7, 13, 64} {
			got := parseFeeds(t, input, size, jsonx.SpillOptions{})
			if encode(t, got) != encode(t, want) {
				t.Errorf("size %d: %s", size, encode(t, got))
			}
		}
	}
}

func TestSpillParserErrors(t *testing.T) {
	for _, tc := range []struct{ input, message string }{
		{"\ufeff{}", "Unexpected token '\ufeff' in JSON"},
		{"\xff\xfe", "Invalid UTF-8 byte sequence in JSON stream"},
		{"\xed\xa0", "Invalid UTF-8 byte sequence in JSON stream"},
		{"true\xf0\x90", "Incomplete UTF-8 byte sequence at end of JSON stream"},
		{`"\u00xz"`, "Invalid JSON string escape or control character"},
		{`"\u0"`, "Invalid JSON string escape or control character"},
		{"\"a\n", "Invalid JSON string escape or control character"},
		{"-x", "Expected digit after minus sign in JSON number"},
		{"01", "Leading zeros are not allowed in JSON numbers"},
		{"1. ", "Expected fractional digits after decimal point in JSON number"},
		{"1e]", "Expected exponent digits in JSON number"},
		{"1e+x", "Expected exponent digits after sign in JSON number"},
		{"-", "Incomplete JSON number at end of input"},
		{"1.", "Incomplete JSON number at end of input"},
		{"1e", "Incomplete JSON number at end of input"},
		{"1E-", "Incomplete JSON number at end of input"},
		{"tru ", "Unexpected token in JSON literal 'true'"},
		{"[1,]", "Unexpected token ']' in JSON"},
		{"{x", "Expected object key or '}', got 'x'"},
		{`{"a":0,}`, "Expected object key after ',', got '}'"},
		{`{"a"1`, "Expected ':' after object key, got '1'"},
		{"[1 2", "Expected ',' or ']' in JSON array, got '2'"},
		{`{"a":1]`, "Expected ',' or '}' in JSON object, got ']'"},
		{"true false", "Unexpected trailing token 'f' after JSON value"},
		{"😀", "Unexpected token '" + jsonx.FromUTF16([]uint16{0xd83d}) + "' in JSON"},
		{"", "Unexpected end of JSON input"},
		{"nul", "Unexpected end of JSON input"},
		{`"\ud800\u0`, "Unexpected end of JSON input"},
	} {
		for _, size := range []int{1, 64} {
			p := jsonx.NewSpillParser(t.Context(), jsonx.SpillOptions{})
			var err error
			for i := 0; i < len(tc.input) && err == nil; i += size {
				err = p.Feed([]byte(tc.input[i:min(i+size, len(tc.input))]))
			}
			if err == nil {
				_, err = p.Finish()
			}
			var typed *jsonx.StreamParseError
			if !errors.As(err, &typed) || typed.ErrorName() != "JsonStreamParseError" || err.Error() != tc.message {
				t.Errorf("%q size %d: got %v, want %s", tc.input, size, err, tc.message)
			}
			if (strings.Contains(tc.message, "UTF-8") || strings.HasPrefix(tc.message, "Invalid JSON string")) && errors.Unwrap(err) == nil {
				t.Errorf("%q missing cause", tc.input)
			}
		}
	}
}

type parserStore struct {
	memoryStore
	allocated []jsonx.BlobEncoding
	failure   error
	readErr   error
}

func (s *parserStore) PutStream(_ context.Context, key string, r io.Reader) error {
	if s.failure != nil {
		return s.failure
	}
	b, err := io.ReadAll(r)
	s.readErr = err
	if err == nil {
		s.blobs.Set(key, b)
	}
	return err
}

func (s *parserStore) options(schema *jsonx.SpillSchema) jsonx.SpillOptions {
	s.blobs = jsonx.NewObject()
	threshold := 128
	return jsonx.SpillOptions{Store: s, Schema: schema, ThresholdBytes: &threshold, AllocateFileKey: func(enc jsonx.BlobEncoding) (string, error) {
		s.allocated = append(s.allocated, enc)
		return strconv.Itoa(len(s.allocated)), nil
	}}
}

func TestSpillParserStrings(t *testing.T) {
	for _, size := range []int{1, 2, 5, 13, 17, 23, 64} {
		for _, input := range []string{
			"\"\ufeff" + strings.Repeat(`中文😀\n\t\\\"\uD83D\uDE00`, 30) + `"`,
			`"` + strings.Repeat("abcd", 50) + `\udfff` + strings.Repeat("1234", 50) + `"`,
			`"` + strings.Repeat("世界", 50) + `\ud800` + strings.Repeat("test", 50) + `"`,
			`"` + strings.Repeat("abcd", 50) + `\nAB==more"`,
		} {
			var store parserStore
			v := parseFeeds(t, input, size, store.options(&jsonx.SpillSchema{Text: true}))
			if !jsonx.IsLazyText(v) || len(store.gets) != 0 {
				t.Fatalf("size %d: expected lazy text without reads", size)
			}
			got, err := jsonx.UnspillText(t.Context(), v, &store, nil)
			if err != nil {
				t.Fatal(err)
			}
			want, err := jsonx.Parse(input)
			if err != nil || got != want {
				t.Fatalf("size %d: got %q, want %q, err %v", size, got, want, err)
			}
		}
	}
}

func TestSpillParserSchema(t *testing.T) {
	text := &jsonx.SpillSchema{Text: true}
	schema := &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
		"blocks": {Items: &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{"source": {Fields: map[string]*jsonx.SpillSchema{"data": text}}}}},
		"link":   text,
	}}
	data := strings.Repeat("abcd", 50)
	input := `{"blocks":[{"source":{"d\u0061ta":"` + data + `"},"data":"` + data + `"}],"toString":"` + data + `","link":"https://` + data + `","link":"small"}`
	var store parserStore
	v := parseFeeds(t, input, 31, store.options(schema))
	if len(store.allocated) != 2 || store.allocated[0] != jsonx.BlobBase64Binary || store.allocated[1] != jsonx.BlobUTF8 {
		t.Fatalf("allocations %v", store.allocated)
	}
	plain, err := jsonx.UnspillAll(t.Context(), v, &store, nil)
	if err != nil {
		t.Fatal(err)
	}
	want, err := jsonx.Parse(input)
	if err != nil || encode(t, plain) != encode(t, want) {
		t.Fatalf("unexpected document %s", encode(t, plain))
	}
}

func TestSpillParserFailure(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	reason := errors.New("cancelled")
	p := jsonx.NewSpillParser(ctx, jsonx.SpillOptions{})
	cancel(reason)
	if err := p.Feed(nil); err != reason {
		t.Fatal(err)
	}
	if _, err := p.Finish(); err != reason {
		t.Fatal(err)
	}
	input := `"` + strings.Repeat("abcd", 50) + `"`
	var store parserStore
	opts := store.options(&jsonx.SpillSchema{Text: true})
	p = jsonx.NewSpillParser(t.Context(), opts)
	if err := p.Feed([]byte(input + "\xff")); err == nil || len(store.allocated) != 0 {
		t.Fatalf("invalid chunk: %v, allocations %v", err, store.allocated)
	}
	store.failure = errors.New("R2 boom")
	p = jsonx.NewSpillParser(t.Context(), opts)
	if err := p.Feed([]byte(input)); err != store.failure {
		t.Fatalf("write error: %v", err)
	}
}

func TestSpillParserRunBoundaries(t *testing.T) {
	prefix := `"` + strings.Repeat("abcd", 32)
	input := prefix + `\n"`
	for _, tc := range []struct {
		size     int
		encoding jsonx.BlobEncoding
	}{
		{len(prefix), jsonx.BlobBase64Binary},
		{len(prefix) + 1, jsonx.BlobBase64Binary},
		{len(input), jsonx.BlobUTF8},
	} {
		var store parserStore
		parseFeeds(t, input, tc.size, store.options(&jsonx.SpillSchema{Text: true}))
		if len(store.allocated) != 1 || store.allocated[0] != tc.encoding {
			t.Errorf("size %d: %v", tc.size, store.allocated)
		}
	}
}

func TestSpillParserAbort(t *testing.T) {
	var store parserStore
	p := jsonx.NewSpillParser(t.Context(), store.options(&jsonx.SpillSchema{Items: &jsonx.SpillSchema{Text: true}}))
	data := strings.Repeat("abcd", 32)
	if err := p.Feed([]byte(`["` + data + `","` + data)); err != nil {
		t.Fatal(err)
	}
	reason := errors.New("stop upload")
	p.Abort(reason)
	if store.readErr != reason || store.blobs.Field("1") == nil || store.blobs.Len() != 1 {
		t.Fatalf("upload error %v, stored %d blobs", store.readErr, store.blobs.Len())
	}
}

func TestSpillParserErrorTiming(t *testing.T) {
	for _, input := range []string{"\"\\u\\", "\"\\u1\\n", "\"\\q\""} {
		p := jsonx.NewSpillParser(t.Context(), jsonx.SpillOptions{})
		err := p.Feed([]byte(input))
		var syntax *jsonx.SyntaxError
		if !errors.As(err, &syntax) || err.Error() != "Invalid JSON string escape or control character" {
			t.Fatalf("%q: got %v", input, err)
		}
		if input == "\"\\q\"" && syntax.Error() != "Bad escaped character in JSON at position 2 (line 1 column 3)" {
			t.Error(syntax)
		}
	}
	p := jsonx.NewSpillParser(t.Context(), jsonx.SpillOptions{})
	if err := p.Feed([]byte{'"', 0xe2}); err != nil {
		t.Fatal(err)
	}
	_, err := p.Finish()
	var cause *jsonx.TypeError
	if !errors.As(err, &cause) || cause.Error() != "The encoded data was not valid for encoding utf-8" {
		t.Fatalf("incomplete UTF-8 cause: %v", errors.Unwrap(err))
	}
}

func TestSpillParserAbortDropsStringWriter(t *testing.T) {
	var store parserStore
	opts := store.options(&jsonx.SpillSchema{Text: true})
	opts.ThresholdBytes = new(4)
	p := jsonx.NewSpillParser(t.Context(), opts)
	if err := p.Feed([]byte("\"a")); err != nil {
		t.Fatal(err)
	}
	p.Abort(context.Canceled)
	if err := p.Feed([]byte("QUJD\"")); err != nil {
		t.Fatal(err)
	}
	if v, err := p.Finish(); err != nil || v != "QUJD" || len(store.allocated) != 0 {
		t.Fatal(v, err, store.allocated)
	}
}
