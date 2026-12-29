package pipeline

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// TestConsoleMatchesNode compares with the output of Node recorded by
// testdata/console/generate.mjs.
func TestConsoleMatchesNode(t *testing.T) {
	text, err := os.ReadFile("testdata/console/console.json")
	if err != nil {
		t.Fatal(err)
	}
	cases, err := jsonx.Parse(string(text))
	if err != nil {
		t.Fatal(err)
	}
	for i, item := range cases.(*jsonx.Array).All() {
		test := item.(*jsonx.Object)
		args := consoleValue(test.Field("args")).([]any)
		for _, colors := range []bool{false, true} {
			want, _ := test.String(map[bool]string{false: "plain", true: "colored"}[colors])
			if got := formatConsole(colors, args...); got != want {
				input, _ := jsonx.Encode(test.Field("args"))
				t.Errorf("case %d, colors %v: %.300s\ngot:\n%.1500s\nwant:\n%.1500s", i, colors, input, got, want)
			}
		}
	}
}

// consoleValue decodes the arguments described in generate.mjs.
func consoleValue(raw any) any {
	switch raw := raw.(type) {
	case *jsonx.Array:
		items := make([]any, 0, raw.Len())
		for _, item := range raw.All() {
			items = append(items, consoleValue(item))
		}
		return items
	case *jsonx.Object:
		of := raw.Field("of")
		switch raw.Field("$") {
		case jsonx.Undefined:
			fields := Fields{}
			for name, value := range raw.All() {
				fields = append(fields, F(name, consoleValue(value)))
			}
			return fields
		case "undefined":
			return jsonx.Undefined
		case "-0":
			return math.Copysign(0, -1)
		case "NaN":
			return math.NaN()
		case "Infinity":
			return math.Inf(1)
		case "bigint":
			i, _ := new(big.Int).SetString(of.(string), 10)
			return i
		case "bytes":
			data := []byte{}
			for _, item := range of.(*jsonx.Array).All() {
				b, _ := jsonx.ReadSafeInteger(item)
				data = append(data, byte(b))
			}
			return data
		case "date":
			date, _ := time.Parse(time.RFC3339, of.(string))
			return date
		case "stream":
			return Stream[int]{&resource{}}
		case "map":
			m := map[int]any{}
			for _, item := range of.(*jsonx.Array).All() {
				key, _ := jsonx.ReadSafeInteger(item.(*jsonx.Array).At(0))
				m[int(key)] = consoleValue(item.(*jsonx.Array).At(1))
			}
			return m
		case "error":
			if cause, ok := raw.Get("cause"); ok {
				return &causedError{of.(string), &Thrown{consoleValue(cause)}}
			}
			return errors.New(of.(string))
		}
	}
	return raw
}

type causedError struct {
	message string
	cause   error
}

func (e *causedError) Error() string { return e.message }
func (e *causedError) Unwrap() error { return e.cause }

// The expected texts are what Node prints for the JavaScript value named in the
// comment.
func TestInspectGoValues(t *testing.T) {
	type reply struct {
		Status int
		Body   any `json:"body"`
		note   string
	}
	loop := Fields{F("a", 1), F("self", nil)}
	loop[1].Value = loop
	secret := NewSecret("sk-1")
	raw, err := jsonx.RawNumber("1.0")
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		value any
		want  string
	}{
		"secret":            {Fields{F("s", secret)}, "{ s: [REDACTED] }"},
		"headers":           {Headers{Plain("a", "caf\xe9"), Hidden("b", secret)}, "[ [ 'a', 'café' ], [ 'b', '[REDACTED]' ] ]"},
		"record":            {NewRecord(F("x", 1), F("0", 2)), "{ '0': 2, x: 1 }"},
		"ok":                {Ok(5), "{ ok: true, value: 5 }"},
		"err":               {Err[int](errors.New("x")), "{ ok: false, error: [Error: x] }"},
		"json object":       {jsonx.NewObject(jsonx.M("a", jsonx.NewArray(raw, nil))), "{ a: [ 1.0, null ] }"},
		"struct":            {reply{200, []string{"a"}, "hidden"}, "{ Status: 200, body: [ 'a' ] }"},
		"nil pointer":       {(*reply)(nil), "null"},
		"map":               {map[string]int{"b": 2, "a": 1}, "{ a: 1, b: 2 }"},
		"stringer":          {90 * time.Second, "'1m30s'"},
		"circular":          {loop, "<ref *1> { a: 1, self: [Circular *1] }"},                                    // o.self = o
		"type error":        {&TypeError{"bad"}, "[TypeError: bad]"},                                             // new TypeError
		"abort":             {ErrAborted, "[DOMException [AbortError]: This operation was aborted]"},             // new DOMException
		"wrapped":           {fmt.Errorf("a: %w", &TypeError{"b"}), "[Error: a: b] { [cause]: [TypeError: b] }"}, // new Error('a: b', { cause })
		"thrown value":      {&Thrown{Fields{F("code", 1)}}, "{ code: 1 }"},                                      // throw { code: 1 }
		"thrown by a panic": {&PanicError{Value: &Thrown{"text"}}, "'text'"},                                     // throw 'text'
		"already panicked":  {&streamPanickedError{ErrNotResult}, "[Error: Stream has already panicked] {\n  [cause]: [Error: " + ErrNotResult.Error() + "]\n}"},
	} {
		if got := inspect(test.value, 2, false); got != test.want {
			t.Errorf("%s: got\n%s\nwant\n%s", name, got, test.want)
		}
	}
}

func TestInspectPanic(t *testing.T) {
	var failure error
	guard(func() error { panic(&TypeError{"broken"}) }, func(err error) { failure = err })
	lines := strings.Split(inspect(failure, 2, false), "\n")
	if lines[0] != "TypeError: broken" ||
		!strings.HasPrefix(lines[1], "    at github.com/XiaoMengXinX/Floway-Go/internal/pipeline.TestInspectPanic.func1 (") ||
		!strings.Contains(lines[1], "console_test.go:") {
		t.Errorf("got\n%s", strings.Join(lines, "\n"))
	}
}

func TestTerminalHasColors(t *testing.T) {
	for _, test := range []struct {
		env  map[string]string
		want bool
	}{
		{map[string]string{}, false},
		{map[string]string{"TERM": "xterm-256color"}, true},
		{map[string]string{"TERM": "dumb", "COLORTERM": "truecolor"}, false},
		{map[string]string{"TERM": "unknown"}, false},
		{map[string]string{"TERM": "xterm", "NO_COLOR": "1"}, false},
		{map[string]string{"TERM": "xterm", "NO_COLOR": ""}, true},
		{map[string]string{"TERM": "xterm", "CI": "1"}, false},
		{map[string]string{"CI": "1", "GITHUB_ACTIONS": "1"}, true},
		{map[string]string{"TEAMCITY_VERSION": "8.1"}, false},
		{map[string]string{"TEAMCITY_VERSION": "2024.1"}, true},
	} {
		lookup := func(name string) (string, bool) { value, ok := test.env[name]; return value, ok }
		if got := terminalHasColors(lookup, "linux"); got != test.want {
			t.Errorf("%v: got %v", test.env, got)
		}
	}
}

func TestRedactionReachesEveryContainer(t *testing.T) {
	secret := NewSecret("sk-1")
	fields := Fields{
		F("headers", Headers{Plain("a", "b"), Hidden("authorization", secret)}),
		F("header", Hidden("cookie", secret)),
		F("object", jsonx.NewObject(jsonx.M("list", jsonx.NewArray(1, secret, []any{secret})))),
		F("record", NewRecord(F("token", secret), F("inner", Fields{F("t", secret)}))),
		F("result", Ok(secret)),
		F("failure", Err[int](&Thrown{secret})),
		F("typed", []Secret[string]{secret}),
		F("maps", map[string]Headers{"h": {Hidden("x", secret)}}),
		F("keyed", map[int]Secret[string]{1: secret}),
		F("panic", &PanicError{Value: secret}),
	}
	var got LogEntry
	RedactLogSink(func(entry LogEntry) { got = entry })(LogEntry{Level: LevelError, Stage: "s", Message: "m", Fields: fields, Error: &PanicError{Value: &Thrown{secret}}})

	const want = `{
  headers: [ [ 'a', 'b' ], [ 'authorization', '[REDACTED]' ] ],
  header: [ 'cookie', '[REDACTED]' ],
  object: { list: [ 1, '[REDACTED]', [ '[REDACTED]' ] ] },
  record: { token: '[REDACTED]', inner: { t: '[REDACTED]' } },
  result: { ok: true, value: '[REDACTED]' },
  failure: { ok: false, error: '[REDACTED]' },
  typed: [ '[REDACTED]' ],
  maps: { h: [ [ 'x', '[REDACTED]' ] ] },
  keyed: Map(1) { 1 => '[REDACTED]' },
  panic: [Error: [REDACTED]]
}`
	// Quotes tell a replaced Secret from one that only prints like that.
	if text := inspect(got.Fields, 4, false); text != want {
		t.Errorf("got %s\nwant %s", text, want)
	}
	if thrown := thrownValue(got.Error); thrown != redacted {
		t.Errorf("error holds %v", thrown)
	}
	headers, _ := got.Fields.Get("headers")
	if h := headers.(Headers)[1]; h.IsSecret() || h.Reveal() != redacted {
		t.Errorf("header holds %q", h.Reveal())
	}
	if original, _ := fields.Get("header"); !original.(Header).IsSecret() {
		t.Error("the original entry was modified")
	}
}

func TestLogFieldsKeepTheirOrder(t *testing.T) {
	out, _ := captureConsole(t)
	log := NewLogger("stage", DefaultLogSink)
	log.Info("sent", F("z", 1), F("a", 2), F("z", 3), F("7", 4))
	log.Debug("bare")
	if want := "sent { '7': 4, stage: 'stage', z: 3, a: 2 }\nbare { stage: 'stage' }\n"; out.String() != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

func TestSecretsNeverRender(t *testing.T) {
	secret := Hidden("authorization", NewSecret("sk-1"))
	for _, value := range []any{secret, &secret, Headers{secret}, map[string]any{"h": secret}} {
		texts := []string{}
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
			texts = append(texts, fmt.Sprintf(verb, value))
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range append(texts, string(encoded)) {
			if !strings.Contains(text, redacted) || strings.Contains(text, "sk-1") {
				t.Errorf("rendered as %s", text)
			}
		}
	}
	encoded, _ := json.Marshal(Headers{Plain("a", "caf\xe9"), secret})
	if want := `[["a","café"],["authorization","[REDACTED]"]]`; string(encoded) != want {
		t.Errorf("got %s, want %s", encoded, want)
	}
}

func TestZeroSecret(t *testing.T) {
	var zero Secret[string]
	if !IsSecret(zero) || UnwrapSecret(zero) != "" || zero.Reveal() != "" {
		t.Error("the zero Secret does not hold an empty string")
	}
	h := Hidden("x", zero)
	if _, err := h.Value(); err == nil || !h.IsSecret() || h.Reveal() != "" {
		t.Error("a header with the zero Secret is not secret")
	}
}

func TestConsolePlaceholders(t *testing.T) {
	for _, test := range []struct {
		format string
		arg    any
		want   string
	}{
		{"%o", Fields{F("stage", "s"), F("b", []int{1, 2})}, "{ stage: 's', b: [ 1, 2, [length]: 2 ] }"},
		{"%o", []any{}, "[ [length]: 0 ]"},
		{"%o", []byte{1, 2}, `Uint8Array(2) [
  1,
  2,
  [BYTES_PER_ELEMENT]: 1,
  [length]: 2,
  [byteLength]: 2,
  [byteOffset]: 0,
  [buffer]: ArrayBuffer { [byteLength]: 2 }
]`},
		{"%d", &Thrown{time.Unix(1, 0)}, "1000"},
		{"%d", &Thrown{big.NewInt(123)}, "123n"},
		{"%f", &Thrown{big.NewInt(123)}, "123"},
		{"%j", Fields{F("fn", func() {}), F("a", []any{func() {}})}, `{"a":[null]}`},
		{"%d", &Thrown{[]int{3}}, "3"},
		{"%d", &Thrown{[]int{3, 4}}, "NaN"},
		{"%i", &Thrown{[]any{[]any{"0xF"}, 4}}, "15"},
		{"%f", &Thrown{[]int{3, 4}}, "3"},
		{"%d", []any{nil}, "0"},
		{"%i", &Thrown{"0x"}, "NaN"},
		{"%i", "-0Xz", "NaN"},
		{"%i", "+0xFz", "15"},
		{"%j", Fields{F("b", []byte{1, 2})}, `{"b":{"0":1,"1":2}}`},
		{"%j", Fields{F("nested", Fields{F("z", 1), F("a", 2)})}, `{"nested":{"z":1,"a":2}}`},
	} {
		if got := formatConsole(false, test.format, test.arg); got != test.want {
			t.Errorf("%s: got %q, want %q", test.format, got, test.want)
		}
	}
}

func TestRedactSpecialContainers(t *testing.T) {
	result := new(Result[any])
	result.Value = result
	thrown := new(Thrown)
	thrown.Value = thrown
	failure := new(PanicError)
	failure.Value = failure
	secret := NewSecret("dummy")
	var got LogEntry
	logger := NewLogger("s", RedactLogSink(func(e LogEntry) { got = e }))
	logger.Error("m", failure, F("result", result), F("thrown", thrown), F("panic", failure),
		F("errors", []*Thrown{{Value: secret}}), F("panics", []*PanicError{{Value: secret}}))
	if got.Error != failure {
		t.Error("the error lost its identity")
	}
	checked, _ := got.Fields.Get("result")
	if checked.(Result[any]).Value != "[Circular]" {
		t.Error("result cycle was not broken")
	}
	wrapped, _ := got.Fields.Get("thrown")
	if wrapped.(*Thrown).Value != "[Circular]" {
		t.Error("thrown cycle was not broken")
	}
	failures, _ := got.Fields.Get("errors")
	if failures.([]any)[0].(*Thrown).Value != redacted {
		t.Error("secret retained in typed thrown slice")
	}
	panics, _ := got.Fields.Get("panics")
	if panics.([]any)[0].(*PanicError).Value != redacted {
		t.Error("secret retained in typed panic slice")
	}
	loop, _ := got.Fields.Get("panic")
	if loop.(*PanicError).Value != "[Circular]" {
		t.Error("panic cycle was not broken")
	}
}

func TestRedactNullAndPrototypeFields(t *testing.T) {
	t.Parallel()
	var got LogEntry
	logger := NewLogger("s", RedactLogSink(func(e LogEntry) { got = e }))
	logger.Error("%j %j", (*Thrown)(nil), F("nil", (*Result[int])(nil)), F("__proto__", 1), F("nested", Fields{F("__proto__", 2)}),
		F("map", map[string]int{"__proto__": 1}), F("object", jsonx.NewObject(jsonx.M("__proto__", 2))))
	if line := formatConsole(false, consoleArguments(got)...); line != `null {"stage":"s","nil":null,"nested":{},"map":{},"object":{}}` {
		t.Errorf("got %s", line)
	}
}

func TestConsoleJSONBigInt(t *testing.T) {
	t.Parallel()
	defer func() {
		err, ok := recover().(*TypeError)
		if !ok || err.Error() != "Do not know how to serialize a BigInt" {
			t.Errorf("got %v, want BigInt serialization TypeError", err)
		}
	}()
	DefaultLogSink(LogEntry{Message: "%j", Fields: Fields{F("big", big.NewInt(123))}})
}

func TestLogRawNumberAndUndefined(t *testing.T) {
	_, output := captureConsole(t)
	logger := NewLogger("s", RedactLogSink(DefaultLogSink))
	for _, token := range []string{"9007199254740993", "1e999"} {
		raw, err := jsonx.RawNumber(token)
		if err != nil {
			t.Fatal(err)
		}
		logger.Error("raw", nil, F("v", raw))
		logger.Error("%j %j", &Thrown{raw}, F("v", raw))
		want := "raw { stage: 's', v: { rawJSON: '" + token + "' } }\n" +
			token + ` {"stage":"s","v":{"rawJSON":"` + token + `"}}` + "\n"
		if got := output.String(); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
		output.Reset()
	}
	o := jsonx.NewObject()
	o.Define("x", jsonx.Undefined)
	logger.Error("obj", nil, F("o", o))
	logger.Error("err", &Thrown{jsonx.Undefined})
	if got := output.String(); got != "obj { stage: 's', o: { x: undefined } }\nerr { stage: 's' }\n" {
		t.Errorf("undefined: %q", got)
	}
}

func TestConsolePrimitiveConversion(t *testing.T) {
	t.Parallel()
	raw, err := jsonx.RawNumber("9007199254740993")
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []any{raw, jsonx.NewArray(jsonx.NewArray(raw)), jsonx.NewObject(jsonx.M("toString", "x")), map[string]string{"toString": "x"}} {
		for _, verb := range []string{"%d", "%i", "%f"} {
			func() {
				defer func() {
					if err, ok := recover().(*TypeError); !ok || err.Error() != "Cannot convert object to primitive value" {
						t.Errorf("%s with %T: %v", verb, value, err)
					}
				}()
				NewLogger("s", RedactLogSink(DefaultLogSink)).Error(verb, &Thrown{value})
			}()
		}
	}
}

func TestConsoleSpecialObjects(t *testing.T) {
	t.Parallel()
	compiled := compileTerminal(t, nil)
	terminal := MustTerminal(TerminalDef{Name: "t", Response: Spec{}})
	var line string
	log := NewLogger("s", RedactLogSink(func(e LogEntry) { line = formatConsole(false, consoleArguments(e)...) }))
	for _, test := range []struct {
		format string
		err    error
		fields Fields
		want   string
	}{
		{"%s", &Thrown{[]byte{1, 2}}, nil, "1,2 { stage: 's' }"},
		{"pipeline", nil, Fields{F("p", compiled)}, "pipeline { stage: 's', p: CompiledPipelineHandle { name: 'p' } }"},
		{"terminal", nil, Fields{F("t", terminal)}, "terminal { stage: 's', t: TailHandle { name: 't' } }"},
		{"%o", nil, Fields{F("f", func() {})}, "{ stage: 's', f: [Function (anonymous)] { [length]: 0, [name]: '' } }"},
	} {
		log.Error(test.format, test.err, test.fields...)
		if line != test.want {
			t.Errorf("%s: got %q, want %q", test.format, line, test.want)
		}
	}
}
