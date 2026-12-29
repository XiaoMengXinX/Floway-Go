package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	scenario := func(c *testvec.Case) { runScenario(c) }
	testvec.RunWith(t, testvec.Options{Markers: vectorMarkers}, testvec.Handlers{
		"graph-scenarios":   checkGraphScenario,
		"runtime-scenarios": scenario,
		"custody-scenarios": scenario,
		"stream-scenarios":  scenario,

		"assertExactSpec": func(c *testvec.Case) {
			record, ok := recordArg(c, 0)
			if !ok {
				return
			}
			c.Check(jsonx.Undefined, assertExactSpec(record, specOf(c.Arg(1)), testvec.Arg[string](c, 2)))
		},
		"assertHandoff": func(c *testvec.Case) {
			out, ok := recordArg(c, 0)
			if !ok {
				return
			}
			in, _ := recordArg(c, 1)
			consumes := normalizeConsumes(keysOf(c.Arg(3)))
			c.Check(jsonx.Undefined, assertHandoff(out, in, specOf(c.Arg(2)), consumes, testvec.Arg[string](c, 4)))
		},

		"ok":  func(c *testvec.Case) { c.Check(resultObject(Ok(c.Arg(0))), nil) },
		"err": func(c *testvec.Case) { c.Check(resultObject(Err[any](thrown(c.Arg(0)))), nil) },
		"isResult": func(c *testvec.Case) {
			c.Check(IsResult(c.Arg(0)), nil)
		},
		"isSecret":     func(c *testvec.Case) { c.Check(IsSecret(c.Arg(0)), nil) },
		"unwrapSecret": func(c *testvec.Case) { c.Check(wireValue(UnwrapSecret(c.Arg(0))), nil) },
		"secret":       checkSecretRenderings,

		"getHeader": func(c *testvec.Case) {
			value, ok, err := headersArg(c).Get(testvec.Arg[string](c, 1))
			if !ok {
				c.Check(jsonx.Undefined, err)
				return
			}
			c.Check(value, err)
		},
		"getHeaders": func(c *testvec.Case) {
			c.Check(headersArg(c).GetAll(testvec.Arg[string](c, 1)))
		},
		"hasHeader": func(c *testvec.Case) {
			c.Check(headersArg(c).Has(testvec.Arg[string](c, 1)), nil)
		},
		"setHeader": func(c *testvec.Case) {
			header := headerOf(testvec.Arg[string](c, 1), c.Arg(2))
			c.Check(headerEntries(headersArg(c).With(header)), nil)
		},
		"deleteHeader": func(c *testvec.Case) {
			c.Check(headerEntries(headersArg(c).Without(testvec.Arg[string](c, 1))), nil)
		},
		"filterHeaders": func(c *testvec.Case) {
			predicate := testvec.Arg[*jsonx.Object](c, 1)
			keep := Header.IsSecret
			if dropped, ok := predicate.Array("dropLower"); ok {
				keep = func(h Header) bool {
					for _, name := range dropped.All() {
						if name == strings.ToLower(h.Name) {
							return false
						}
					}
					return true
				}
			}
			c.Check(headerEntries(headersArg(c).Filter(keep)), nil)
		},
		"headersToPlainEntries": func(c *testvec.Case) {
			c.Check(headersArg(c).PlainEntries())
		},
		"headersFromWebHeaders": func(c *testvec.Case) {
			web := http.Header{}
			for _, entry := range headersArg(c) {
				web.Add(entry.Name, entry.Reveal())
			}
			c.Check(headerEntries(HeadersFromHTTP(web)), nil)
		},

		"createStageLogger": checkStageLogger,
		"redactLogSink":     checkRedaction,
		"defaultLogSink":    checkDefaultLogSink,
		"createHostScope":   checkDefaultBackgroundLogging,
	})
}

// undefinedMember keeps a property present during vector decoding.
type undefinedMember struct{}

type instance struct{ fields Fields }

func (i *instance) VectorValue() any { return wireValue(i.fields) }

// secretMatcher expects a Secret of a value.
type secretMatcher struct{ value any }

func (want secretMatcher) Match(got any) string {
	if !IsSecret(got) {
		return fmt.Sprintf("got %T, want a Secret", got)
	}
	return testvec.Diff(want.value, wireValue(UnwrapSecret(got)))
}

// resourceRef stands for a resource in results, by the name of its variable.
type resourceRef struct{ name string }

func (want resourceRef) Match(got any) string {
	if got != any(want) {
		return fmt.Sprintf("got %v, want resource %s", got, want.name)
	}
	return ""
}

var vectorMarkers = testvec.Markers{
	"$undefined": func(d *testvec.Decoder, _ *jsonx.Object) (any, error) {
		if d.Expected {
			return jsonx.Undefined, nil
		}
		return undefinedMember{}, nil
	},
	"$error": func(d *testvec.Decoder, marker *jsonx.Object) (any, error) {
		raw, ok := marker.Object("$error")
		if !ok {
			return nil, errors.New("want an object")
		}
		if d.Expected {
			return d.Error(raw)
		}
		message, _ := raw.String("message")
		return errors.New(message), nil
	},
	"$secret": func(d *testvec.Decoder, marker *jsonx.Object) (any, error) {
		value, err := d.Decode(marker.Field("$secret"))
		if err != nil {
			return nil, err
		}
		if d.Expected {
			return secretMatcher{value}, nil
		}
		if text, ok := value.(string); ok {
			return NewSecret(text), nil
		}
		return NewSecret(value), nil
	},
	"$resource": func(_ *testvec.Decoder, marker *jsonx.Object) (any, error) {
		name, _ := marker.String("$resource")
		return resourceRef{name}, nil
	},
	"$cycle": func(d *testvec.Decoder, marker *jsonx.Object) (any, error) {
		value, err := d.Decode(marker.Field("$cycle"))
		if err != nil {
			return nil, err
		}
		fields := append(goValue(value).(Fields), F("self", nil))
		fields[len(fields)-1].Value = fields
		return fields, nil
	},
	"$cycleArray": func(d *testvec.Decoder, marker *jsonx.Object) (any, error) {
		value, err := d.Decode(marker.Field("$cycleArray"))
		if err != nil {
			return nil, err
		}
		items := append(goValue(value).([]any), nil)
		items[len(items)-1] = items
		return items, nil
	},
	"$instance": func(d *testvec.Decoder, marker *jsonx.Object) (any, error) {
		value, err := d.Decode(marker.Field("$instance"))
		if err != nil {
			return nil, err
		}
		return &instance{goValue(value).(Fields)}, nil
	},
}

// goValue converts JSON containers to the ones that log fields consist of.
func goValue(v any) any {
	switch v := v.(type) {
	case undefinedMember:
		return jsonx.Undefined
	case *jsonx.Object:
		fields := Fields{}
		for key, value := range v.All() {
			fields = append(fields, F(key, goValue(value)))
		}
		return fields
	case *jsonx.Array:
		items := make([]any, 0, v.Len())
		for _, item := range v.All() {
			items = append(items, goValue(item))
		}
		return items
	}
	return v
}

// wireValue is the inverse of goValue, for comparison with vectors.
func wireValue(v any) any {
	switch v := v.(type) {
	case Fields:
		object := jsonx.NewObject()
		for _, field := range v {
			object.Set(field.Name, wireValue(field.Value))
		}
		return object
	case []any:
		items := make([]any, len(v))
		for i, item := range v {
			items[i] = wireValue(item)
		}
		return jsonx.NewArray(items...)
	case undefinedMember:
		return jsonx.Undefined
	case *Thrown:
		return wireValue(v.Value)
	}
	return v
}

// thrown converts a JavaScript value to an error; undefined gives nil only
// where the caller treats it as absent.
func thrown(value any) error {
	if err, ok := value.(error); ok {
		return err
	}
	return &Thrown{value}
}

func resultObject(r Result[any]) *jsonx.Object {
	if r.Err != nil {
		return jsonx.NewObject(jsonx.M("ok", false), jsonx.M("error", wireValue(r.Err)))
	}
	return jsonx.NewObject(jsonx.M("ok", true), jsonx.M("value", wireValue(r.Value)))
}

// recordArg returns argument i as a Record. Go's types admit nothing but
// records where the reference checks for plain objects, so for other values it
// only confirms that the vector is about that check.
func recordArg(c *testvec.Case, i int) (Record, bool) {
	object, ok := c.Arg(i).(*jsonx.Object)
	if !ok {
		if want := c.WantError(); want == nil || want.Message != "Expected plain object at CTX" {
			c.Errorf("argument %d is not an object", i)
		}
		return Record{}, false
	}
	var fields []Field
	for key, value := range object.All() {
		fields = append(fields, Field{key, value})
	}
	return NewRecord(fields...), true
}

// specOf converts [[key, presence], ...]; a value that is not a list, as for a
// missing declaration, gives nil.
func specOf(raw any) Spec {
	list, ok := raw.(*jsonx.Array)
	if !ok {
		return nil
	}
	spec := Spec{}
	for _, item := range list.All() {
		slot := item.(*jsonx.Array)
		presence := map[any]Presence{"required": Required, "optional": Optional}[slot.At(1)]
		spec = append(spec, Slot{slot.At(0).(string), presence})
	}
	return spec
}

func keysOf(raw any) Keys {
	var keys Keys
	list, _ := raw.(*jsonx.Array)
	for _, name := range list.All() {
		keys = append(keys, NewKey[any](name.(string)))
	}
	return keys
}

func headerOf(name string, value any) Header {
	if secret, ok := value.(Secret[string]); ok {
		return Hidden(name, secret)
	}
	return Plain(name, value.(string))
}

func headersArg(c *testvec.Case) Headers {
	var headers Headers
	for _, item := range testvec.Arg[*jsonx.Array](c, 0).All() {
		entry := item.(*jsonx.Array)
		headers = append(headers, headerOf(entry.At(0).(string), entry.At(1)))
	}
	return headers
}

func headerEntries(headers Headers) any {
	entries := make([]any, 0, len(headers))
	for _, h := range headers {
		var value any = h.value
		if h.IsSecret() {
			value = h.secret
		}
		entries = append(entries, []any{h.Name, value})
	}
	return entries
}

func checkSecretRenderings(c *testvec.Case) {
	s := NewSecret(c.Arg(0))
	text, err := json.Marshal(map[string]any{"s": s})
	if err != nil {
		c.Fatal(err)
	}
	bare, _ := s.MarshalJSON()
	fields := []any{}
	for _, field := range reflect.VisibleFields(reflect.TypeOf(s)) {
		if field.IsExported() {
			fields = append(fields, field.Name)
		}
	}
	c.Check(jsonx.NewObject(
		jsonx.M("toString", s.String()),
		jsonx.M("toJSON", strings.Trim(string(bare), `"`)),
		jsonx.M("template", fmt.Sprintf("%s", s)),
		jsonx.M("concat", "a"+fmt.Sprint(s)),
		jsonx.M("json", string(text)),
		jsonx.M("inspect", fmt.Sprintf("{ s: %#v }", s)),
		jsonx.M("inspectBare", s.LogValue().String()),
		jsonx.M("keys", jsonx.NewArray(fields...)),
		jsonx.M("frozen", true), // a Secret has no setters
		jsonx.M("isSecret", IsSecret(s)),
		jsonx.M("unwrapped", wireValue(UnwrapSecret(s))),
	), nil)
	for _, verb := range []string{"%v", "%+v", "%q", "%x", "%d"} {
		if got := fmt.Sprintf(verb, struct{ S any }{s}); !strings.Contains(got, redacted) {
			c.Errorf("%s renders %s", verb, got)
		}
	}
}

func entryOf(raw *jsonx.Object) LogEntry {
	level, _ := raw.String("level")
	stage, _ := raw.String("stage")
	message, _ := raw.String("message")
	entry := LogEntry{Level: LogLevel(level), Stage: stage, Message: message}
	if value, ok := raw.Get("error"); ok {
		entry.Error = thrown(goValue(value))
	}
	switch fields := raw.Field("fields").(type) {
	case *jsonx.Object:
		entry.Fields = goValue(fields).(Fields)
	case Fields:
		entry.Fields = fields
	}
	return entry
}

func entryObject(entry LogEntry) *jsonx.Object {
	return wireValue(entry.Members()).(*jsonx.Object)
}

func checkStageLogger(c *testvec.Case) {
	args := c.Args()
	log := func(l *Logger, level string) {
		arg := func(i int) any {
			if i >= len(args) || args[i] == (undefinedMember{}) {
				return nil
			}
			return goValue(args[i])
		}
		fields := func(i int) Fields { fields, _ := arg(i).(Fields); return fields }
		switch level {
		case "debug":
			l.Debug("m", fields(3)...)
		case "info":
			l.Info("m", fields(3)...)
		case "warn":
			l.Warn("m", fields(3)...)
		case "error":
			var err error
			if len(args) > 3 && args[3] != (undefinedMember{}) {
				err = thrown(args[3])
			}
			l.Error("m", err, fields(4)...)
		}
	}
	if len(args) == 1 {
		var results []any
		for _, level := range []string{"debug", "info", "warn", "error"} {
			log(NewLogger(args[0].(string), nil), level)
			results = append(results, jsonx.Undefined)
		}
		c.Check(results, nil)
		return
	}
	var entries []any
	var got LogEntry
	log(NewLogger(args[0].(string), func(entry LogEntry) {
		got = entry
		entries = append(entries, entryObject(entry))
	}), args[1].(string))
	result, _ := c.Raw.Object("result")
	want, _ := result.Array("entries")
	keyOrder, _ := result.Array("keyOrder")
	c.Diff("entries", want, entries)
	c.Diff("keyOrder", keyOrder, entryKeys(got))
}

func entryKeys(entry LogEntry) []string {
	var keys []string
	for _, field := range entry.Members() {
		keys = append(keys, field.Name)
	}
	return keys
}

func checkRedaction(c *testvec.Case) {
	raw := testvec.Arg[*jsonx.Object](c, 0)
	result, _ := c.Raw.Object("result")
	want := result.Field("entry")
	entry := entryOf(raw)
	if raw.Has("shared") {
		shared := Fields{F("t", NewSecret("x"))}
		entry = LogEntry{Level: LevelInfo, Stage: "s", Message: "m", Fields: Fields{F("a", shared), F("b", shared), F("c", []any{shared, shared})}}
		want = result
	}
	original := slices.Clone(entry.Fields)
	var got LogEntry
	RedactLogSink(func(entry LogEntry) { got = entry })(entry)
	c.Diff("entry", want, entryObject(got))
	if keyOrder, ok := result.Array("keyOrder"); ok {
		c.Diff("keyOrder", keyOrder, entryKeys(got))
	}
	for i, field := range entry.Fields {
		if field.Name != original[i].Name || !sameValue(field.Value, original[i].Value) {
			c.Errorf("field %s of the original entry was modified", field.Name)
		}
	}
}

// captureConsole collects what is written to standard output and error.
func captureConsole(tb testing.TB) (out, err *bytes.Buffer) {
	out, err = new(bytes.Buffer), new(bytes.Buffer)
	oldOut, oldErr := stdout, stderr
	stdout = console{out, func() bool { return false }}
	stderr = console{err, func() bool { return false }}
	tb.Cleanup(func() { stdout, stderr = oldOut, oldErr })
	return out, err
}

func checkDefaultLogSink(c *testvec.Case) {
	out, err := captureConsole(c)
	entry := entryOf(testvec.Arg[*jsonx.Object](c, 0))
	DefaultLogSink(entry)
	calls, _ := c.Raw.Array("result")
	want := calls.At(0).(*jsonx.Object)
	c.Diff("args", want.Field("args"), wireValue(consoleArguments(entry)))
	args, _ := want.Array("args")
	line := formatConsole(false, goValue(args).([]any)...) + "\n"
	if method := want.Field("method"); method == "warn" || method == "error" {
		out, err = err, out
	}
	if out.String() != line || err.Len() > 0 {
		c.Errorf("printed %q and to the other stream %q, want %q", out, err, line)
	}
}

// checkDefaultBackgroundLogging causes the three failures named by the vector.
func checkDefaultBackgroundLogging(c *testvec.Case) {
	var entries []any
	var options HostOptions
	printed, printedErr := captureConsole(c)
	if testvec.Arg[*jsonx.Object](c, 0).Field("customSink") == true {
		options.OnLog = func(entry LogEntry) { entries = append(entries, entryObject(entry)) }
	}
	host := NewHost(c.Context(), options)
	release := make(chan struct{})
	terminal := func(name string, execute func(*StageScope) (Record, error)) *Compiled {
		return must(Compile(MustCompose(PipelineDef{
			Name: name, Spaces: []*Space{DefineSpace()},
			Stages: []Stage{MustTerminal(TerminalDef{Name: name, Response: Spec{},
				Execute: func(_ context.Context, _ Record, scope *StageScope) (Record, error) { return execute(scope) },
			})},
		})))
	}

	detaching := host.Run(terminal("detach", func(scope *StageScope) (Record, error) {
		return Record{}, scope.Detach(func(context.Context, any, *Logger) error { return &Thrown{NewSecret("x")} })
	}), Record{}, nil)
	if _, err := detaching.Wait(); err != nil {
		c.Fatal(err)
	}
	host.DrainBackground()

	late := host.Run(terminal("late", func(*StageScope) (Record, error) {
		<-release
		return Record{}, errors.New("late")
	}), Record{}, nil)
	if err := errors.Join(host.Cancel(detaching), host.Cancel(late)); err != nil {
		c.Fatal(err)
	}
	close(release)
	host.DrainBackground()

	stream, err := NewStream(&host.Scope, StreamOptions{}, func(_ context.Context, _ *Scope, yield Yield[int]) error {
		yield.Ok(1)
		return errors.New("drain")
	})
	if err != nil {
		c.Fatal(err)
	}
	reader, err := stream.Open(host)
	if err != nil {
		c.Fatal(err)
	}
	reader.Next()
	if err := errors.Join(reader.Discard(), host.Close()); err != nil {
		c.Fatal(err)
	}
	host.DrainBackground()

	if options.OnLog == nil {
		want := ""
		calls, _ := c.Raw.Array("result")
		for _, call := range calls.All() {
			args := goValue(c.Decode(call)).([]any)
			want += formatConsole(false, args...) + "\n"
		}
		if printed.Len() > 0 || printedErr.String() != want {
			c.Errorf("printed %q and %q, want only the latter to be %q", printed, printedErr, want)
		}
		return
	}
	c.Check(entries, nil)
}
