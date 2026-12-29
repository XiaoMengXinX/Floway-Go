package testvec

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Handlers maps vector file names without extension to the test of one case.
type Handlers map[string]func(c *Case)

// Options customizes [RunWith].
type Options struct {
	// Dir holds the vector files; "testdata/vectors" if empty.
	Dir string
	// Markers are the module's additional marker objects.
	Markers Markers
	// Parallel runs cases concurrently. Handlers and markers must not share
	// mutable state then.
	Parallel bool
}

// Run tests every vector file of testdata/vectors in the current package.
func Run(t *testing.T, handlers Handlers) {
	t.Helper()
	RunWith(t, Options{}, handlers)
}

// RunWith is [Run] with options.
func RunWith(t *testing.T, options Options, handlers Handlers) {
	t.Helper()
	if options.Dir == "" {
		options.Dir = filepath.Join("testdata", "vectors")
	}
	files, err := filepath.Glob(filepath.Join(options.Dir, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".json")
		found[name] = true
		handler := handlers[name]
		if handler == nil {
			t.Errorf("no handler for vector file %s", file)
			continue
		}
		RunFile(t, file, options, handler)
	}
	for name := range handlers {
		if !found[name] {
			t.Errorf("no vector file for handler %s in %s", name, options.Dir)
		}
	}
}

// RunFile runs a single file when a vector directory spans several packages.
func RunFile(t *testing.T, file string, options Options, handler func(*Case)) {
	t.Helper()
	name := strings.TrimSuffix(filepath.Base(file), ".json")
	t.Run(name, func(t *testing.T) {
		for _, raw := range load(t, file) {
			t.Run(caseName(raw), func(t *testing.T) {
				if options.Parallel {
					t.Parallel()
				}
				c := &Case{TB: t, Raw: raw, markers: options.Markers}
				handler(c)
			})
		}
	})
}

func load(t *testing.T, file string) []*jsonx.Object {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	value, err := jsonx.Parse(string(data))
	if err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	array, ok := value.(*jsonx.Array)
	if !ok || array.Len() == 0 {
		t.Fatalf("%s: want a non-empty array", file)
	}
	cases := make([]*jsonx.Object, 0, array.Len())
	for i, item := range array.All() {
		object, ok := item.(*jsonx.Object)
		if !ok {
			t.Fatalf("%s: item %d is not an object", file, i)
		}
		cases = append(cases, object)
	}
	return cases
}

func caseName(raw *jsonx.Object) string {
	name, _ := raw.String("name")
	return strings.ReplaceAll(jsonx.ToWellFormed(name), "/", "∕")
}

// Case is one vector under test.
type Case struct {
	testing.TB
	// Raw is the vector as written in the file.
	Raw     *jsonx.Object
	markers Markers
}

// Decode decodes a raw part of the vector as input.
func (c *Case) Decode(raw any) any {
	c.Helper()
	return c.decode(raw, false)
}

// Expect decodes a raw part of the vector as an expected value for [Diff].
func (c *Case) Expect(raw any) any {
	c.Helper()
	return c.decode(raw, true)
}

func (c *Case) decode(raw any, expected bool) any {
	c.Helper()
	d := Decoder{markers: c.markers, Expected: expected}
	value, err := d.Decode(raw)
	if err != nil {
		c.Fatalf("invalid vector: %v", err)
	}
	return value
}

// Args decodes all arguments.
func (c *Case) Args() []any {
	c.Helper()
	raw, ok := c.Raw.Array("args")
	if !ok {
		c.Fatal("invalid vector: no args")
	}
	return c.Decode(raw).(*jsonx.Array).Items()
}

// Arg decodes argument i, which is jsonx.Undefined beyond the last one.
func (c *Case) Arg(i int) any {
	c.Helper()
	raw, _ := c.Raw.Array("args")
	if i >= raw.Len() {
		return jsonx.Undefined
	}
	return c.Decode(raw.At(i))
}

// CheckJS compares a successful result including explicitly undefined properties.
func (c *Case) CheckJS(got any) {
	c.Helper()
	if want := c.WantError(); want != nil {
		c.Fatalf("expected error %s", describe(want))
	}
	d := Decoder{markers: c.markers, Expected: true, keepUndefined: true}
	want, err := d.Decode(c.Raw.Field("result"))
	if err != nil {
		c.Fatalf("invalid vector: %v", err)
	}
	if diff := Diff(want, got); diff != "" {
		c.Errorf("result: %s", diff)
	}
}

// JSArg decodes argument i with explicitly undefined object properties intact.
func (c *Case) JSArg(i int) any {
	c.Helper()
	args, _ := c.Raw.Array("args")
	if i >= args.Len() {
		return jsonx.Undefined
	}
	d := Decoder{markers: c.markers, keepUndefined: true}
	v, err := d.Decode(args.At(i))
	if err != nil {
		c.Fatalf("invalid vector: %v", err)
	}
	return v
}

// Arg decodes argument i, which must have type T.
func Arg[T any](c *Case, i int) T {
	c.Helper()
	return as[T](c, fmt.Sprintf("args[%d]", i), c.Arg(i))
}

// IntArg decodes argument i, which must be an integer.
func IntArg(c *Case, i int) int {
	c.Helper()
	value, ok := jsonx.ReadSafeInteger(c.Arg(i))
	if !ok {
		c.Fatalf("args[%d] is not an integer", i)
	}
	return int(value)
}

// Field decodes a top-level field of the vector, or returns jsonx.Undefined.
func (c *Case) Field(key string) any {
	c.Helper()
	return c.Decode(c.Raw.Field(key))
}

// Field decodes a top-level field of the vector, which must have type T.
func Field[T any](c *Case, key string) T {
	c.Helper()
	return as[T](c, key, c.Field(key))
}

func as[T any](c *Case, what string, value any) T {
	c.Helper()
	typed, ok := value.(T)
	if !ok {
		c.Fatalf("%s has type %T, want %T", what, value, typed)
	}
	return typed
}

// WantError returns the error the vector expects, or nil.
func (c *Case) WantError() *Error {
	c.Helper()
	if value, _ := c.Raw.Get("error"); value == nil {
		return nil
	}
	raw, ok := c.Raw.Object("error")
	if !ok {
		c.Fatal("invalid vector: error is not an object")
	}
	d := Decoder{markers: c.markers, Expected: true}
	want, err := d.Error(raw)
	if err != nil {
		c.Fatalf("invalid vector: %v", err)
	}
	return want
}

// Check compares the outcome of a call with the vector's result or error.
func (c *Case) Check(got any, err error) {
	c.Helper()
	if want := c.WantError(); want != nil {
		if err == nil {
			c.Errorf("got %s, want error %s", describe(Normalize(got)), describe(want))
		} else {
			c.CheckError(err)
		}
		return
	}
	if err != nil {
		c.Errorf("unexpected error %s", describe(err))
		return
	}
	c.Diff("result", c.Raw.Field("result"), got)
}

// CheckError compares err with the vector's error.
func (c *Case) CheckError(err error) {
	c.Helper()
	want := c.WantError()
	if want == nil {
		if err != nil {
			c.Errorf("unexpected error %s", describe(err))
		}
		return
	}
	if diff := want.Match(err); diff != "" {
		c.Error(diff)
	}
}

// Diff compares got with a raw part of the vector and reports a difference
// under the given label.
func (c *Case) Diff(label string, want, got any) {
	c.Helper()
	if diff := Diff(c.Expect(want), got); diff != "" {
		c.Errorf("%s: %s", label, diff)
	}
}
