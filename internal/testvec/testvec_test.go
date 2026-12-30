package testvec_test

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func expect(t *testing.T, text string) any {
	t.Helper()
	raw, err := jsonx.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	value, err := (&testvec.Decoder{Expected: true}).Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestDiff(t *testing.T) {
	raw, _ := jsonx.RawNumber("1.0")
	object := func(members ...jsonx.Member) *jsonx.Object { return jsonx.NewObject(members...) }
	type kind string
	for _, test := range []struct {
		want  string
		got   any
		equal bool
	}{
		{`1`, 1, true},
		{`1`, raw, false},
		{`{"$rawNumber":"1.0"}`, raw, true},
		{`{"$rawNumber":"1"}`, 1, false},
		{`0`, jsonx.Float(0), true},
		{`{"$number":"-0"}`, 0, false},
		{`{"$number":"-0"}`, math.Copysign(0, -1), true},
		{`{"$number":"NaN"}`, math.Copysign(math.NaN(), -1), true},
		{`{"$number":"NaN"}`, math.Copysign(math.NaN(), 1), true},
		{`{"$number":"NaN"}`, jsonx.Float(0), false},
		{`["a","b"]`, []string{"a", "b"}, true},
		{`["a","b"]`, []string{"a"}, false},
		{`"x"`, kind("x"), true},
		{`null`, (*jsonx.Object)(nil), true},
		{`null`, jsonx.Undefined, false},
		{`{"$undefined":true}`, nil, false},
		{`{"a":1,"b":null}`, object(jsonx.M("a", jsonx.Int(1)), jsonx.M("b", nil)), true},
		{`{"a":1,"b":null}`, object(jsonx.M("b", nil), jsonx.M("a", jsonx.Int(1))), false},
		{`{"a":1,"b":null}`, testvec.AnyOrder(object(jsonx.M("b", nil), jsonx.M("a", jsonx.Int(1)))), true},
		{`{"a":1,"b":null}`, testvec.AnyOrder(object(jsonx.M("b", nil), jsonx.M("a", jsonx.Int(2)))), false},
		{`[{"a":1,"b":null}]`, testvec.AnyOrder([]any{object(jsonx.M("b", nil), jsonx.M("a", jsonx.Int(1)))}), true},
		{`{"a":1,"b":null}`, object(jsonx.M("a", jsonx.Int(1))), false},
		{`{"a":{"$undefined":true}}`, object(), true},
		{`{"a":{"$undefined":true}}`, object(jsonx.M("a", nil)), false},
		{`{"$json":"{\"a\":1,\"b\":2}"}`, object(jsonx.M("b", jsonx.Int(2)), jsonx.M("a", jsonx.Int(1))), false},
		{`{"$json":"{\"a\":1,\"b\":2}"}`, object(jsonx.M("a", jsonx.Int(1)), jsonx.M("b", jsonx.Int(2))), true},
		{`{"$lazyText":[{"$json":"{\"kind\":\"inline\",\"text\":\"hello\"}"}]}`, "hello", true},
		{`{"$bytes":"YWI="}`, []byte("ab"), true},
		{`{"$bytes":"YWI="}`, "ab", false},
		{`{"$sha256":"fb8e20fc2e4c3f248c60c39bd652f3c1347298bb977b8b4d5903b85055620603","byteLength":2}`, []byte("ab"), true},
		{`{"$sha256":"fb8e20fc2e4c3f248c60c39bd652f3c1347298bb977b8b4d5903b85055620603","byteLength":2}`, []byte("ac"), false},
		{`{"$set":["a"]}`, &testvec.Set{Items: []any{"a"}}, true},
		{`{"$map":[["a",1]]}`, &testvec.Map{Entries: [][2]any{{"a", 2}}}, false},
		{`{"$stream":["a"],"$error":{"name":"Error","message":"x"}}`, &testvec.Stream{Items: []any{"a"}}, false},
		{`{"$error":{"name":"TypeError","message":"x"}}`, jsonx.TypeErrorf("x"), true},
		{`{"$error":{"name":"TypeError","message":"x"}}`, errors.New("x"), false},
		{`{"$error":{"name":"Error","message":"o: x","cause":{"name":"TypeError","message":"x"}}}`, fmt.Errorf("o: %w", jsonx.TypeErrorf("x")), true},
		{`{"$error":{"name":"Error","message":"x","cause":{"name":"TypeError","message":"x"}}}`, errors.New("x"), false},
		{`{"$error":{"name":"Error","message":"x","cause":{"type":"error","message":5}}}`, eventError{jsonx.Int(5)}, true},
		{`{"$error":{"name":"Error","message":"x","cause":{"type":"error","message":5}}}`, eventError{"5"}, false},
		{`{"$error":{"name":"Error","message":"x","cause":{"type":"error","message":"y"}}}`, eventError{"y"}, true},
		{`{"$error":{"name":"Error","message":"x","cause":{"type":"error","message":"y"}}}`, fmt.Errorf("x%w", errors.New("")), false},
		{`{"$error":{"name":"TypeError","message":"x","native":true}}`, jsonx.TypeErrorf("x"), true},
		{`{"$error":{"name":"TypeError","message":"x","native":true}}`, jsonx.TypeErrorf("y"), false},
		{`{"$error":{"name":"Error","message":"x","code":"E1"}}`, errors.New("x"), false},
		{`{"$error":{"name":"Error","message":"x","code":"E1"}}`, &codedError{Code: "E1"}, true},
		{`{"$error":{"name":"Error","message":"x","code":"E1"}}`, &codedError{Code: "E2"}, false},
		{`{"$error":{"name":"Error","message":"x","code":{"$undefined":true}}}`, &codedError{}, true},
		{`{"$error":{"name":"Error","message":"x","code":"E1"}}`, testvec.WithErrorFields(errors.New("x"), jsonx.M("code", "E1")), true},
		{`{"$stream":[],"$error":{"name":"Error","message":"o: x","cause":{"name":"TypeError","message":"x"}}}`,
			&testvec.Stream{Err: testvec.ErrorOf(fmt.Errorf("o: %w", jsonx.TypeErrorf("x")))}, true},
		{`{"$stream":[],"$error":{"name":"Error","message":"o: x","cause":{"name":"TypeError","message":"x"}}}`,
			&testvec.Stream{Err: testvec.ErrorOf(errors.New("o: x"))}, false},
		{`{"$stream":[],"$error":{"name":"Error","message":"o: x","cause":{"name":"TypeError","message":"x"}}}`,
			&testvec.Stream{Err: testvec.ErrorOf(fmt.Errorf("o: %w", errors.New("x")))}, false},
		{`{"$concat":["a",{"$repeat":["b",2]}]}`, "abb", true},
	} {
		if diff := testvec.Diff(expect(t, test.want), test.got); (diff == "") != test.equal {
			t.Errorf("want %s, got %v: diff %q", test.want, test.got, diff)
		}
	}
}

// eventError is caused by the event {type: "error", message}.
type eventError struct{ message any }

func (eventError) Error() string   { return "x" }
func (e eventError) Unwrap() error { return eventCause(e) }

type eventCause struct{ message any }

func (eventCause) Error() string { return "event" }
func (e eventCause) VectorValue() any {
	return jsonx.NewObject(jsonx.M("type", "error"), jsonx.M("message", e.message))
}

type codedError struct{ Code string }

func (*codedError) Error() string { return "x" }

func TestWithErrorFieldsKeepsNil(t *testing.T) {
	if err := testvec.WithErrorFields(nil, jsonx.M("code", "E1")); err != nil {
		t.Errorf("got %v", err)
	}
}

func TestDecodeAccountsForEveryMember(t *testing.T) {
	cases := `[
		{"valid": false, "value": [{"$typo": true}]},
		{"valid": false, "value": {"a": 1, "$typo": true}},
		{"valid": true,  "value": {"$bytes": "YWI="}},
		{"valid": false, "value": {"$bytes": "YWI=", "chunkLengths": [2]}},
		{"valid": false, "value": {"chunkLengths": [2], "$bytes": "YWI="}},
		{"valid": false, "value": {"$bytes": "YWI=", "$utf8": "ab"}},
		{"valid": true,  "value": {"$sha256": "00", "byteLength": 2}},
		{"valid": false, "value": {"$sha256": "00", "byteLength": 2, "chunkLengths": [2]}},
		{"valid": false, "value": {"$digest": {"sha256": "00", "length": 2, "extra": 1}}},
		{"valid": true,  "value": {"$error": {"name": "Error", "message": "x"}, "$stream": []}},
		{"valid": false, "value": {"$error": {"name": "Error", "message": "x"}, "$stream": [], "extra": 1}},
		{"valid": true,  "value": {"$left": 1}},
		{"valid": true,  "value": {"right": 2, "$left": 1}},
		{"valid": false, "value": {"$left": 1, "right": 2, "extra": 3}},
		{"valid": true,  "value": {"$utf16": [97]}},
		{"valid": false, "value": {"$utf16": "not-an-array"}},
		{"valid": false, "value": {"$utf16": ["a"]}},
		{"valid": false, "value": {"$utf16": [65536]}}
	]`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "decode.json"), []byte(cases), 0o600); err != nil {
		t.Fatal(err)
	}
	markers := testvec.Markers{
		"$left": func(d *testvec.Decoder, marker *jsonx.Object) (any, error) {
			d.Consume("right")
			return jsonx.NewArray(marker.Field("$left"), marker.Field("right")), nil
		},
		// $isValid hands the outcome of decoding its content to the handler.
		"$isValid": func(d *testvec.Decoder, marker *jsonx.Object) (any, error) {
			_, err := d.Decode(marker.Field("$isValid"))
			return err == nil, nil
		},
	}
	testvec.RunWith(t, testvec.Options{Dir: dir, Markers: markers}, testvec.Handlers{
		"decode": func(c *testvec.Case) {
			value := c.Raw.Field("value")
			if got := c.Decode(jsonx.NewObject(jsonx.M("$isValid", value))); got != c.Raw.Field("valid") {
				c.Errorf("%s: accepted=%v", encoded(c, value), got)
			}
		},
	})
}

func encoded(t testing.TB, v any) []byte {
	t.Helper()
	data, err := jsonx.Encode(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
