package shared

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

type caused struct {
	error
	value any
}

func (e caused) CauseValue() jsonx.Value { return e.value }

func TestInternalErrors(t *testing.T) {
	testvec.RunFile(t, "../common/testdata/vectors/internal-error.json", testvec.Options{}, func(c *testvec.Case) {
		name := c.Field("name").(string)
		if c.Field("symbol") == "internalDebugErrorFields" {
			fields := jsonx.NewObject(jsonx.M("name", "E"))
			if name == "fields with stack" {
				fields.Set("stack", "s1\ns2")
				fields.Set("cause", "c")
			}
			got := InternalDebugErrorFields(fields)
			if !got.Has("cause") {
				c.Fatal("missing cause")
			}
			if got.Field("cause") == jsonx.Undefined {
				got.Delete("cause")
			}
			c.Check(got, nil)
			return
		}
		inputs := map[string]any{
			"plain Error":                errors.New("boom"),
			"TypeError with Cause chain": jsonx.WithCause(jsonx.TypeErrorf("a"), jsonx.WithCause(jsonx.RangeErrorf("b"), errors.New("c"))),
			"cause object":               caused{errors.New("x"), jsonx.NewObject(jsonx.M("code", jsonx.Int(1)), jsonx.M("nested", jsonx.NewObject(jsonx.M("deep", true))))},
			"cause string":               caused{errors.New("x"), "because"},
			"cause null":                 caused{errors.New("x"), nil},
			"string":                     "oops", "number": jsonx.Int(7), "null": nil, "object": jsonx.NewObject(),
		}
		value, ok := inputs[name]
		if !ok {
			c.Fatal(name)
		}
		got := ToInternalDebugError(value)
		for obj := got; obj != nil; obj, _ = obj.Object("cause") {
			if stack, _ := obj.String("stack"); stack == "" || !obj.Has("cause") {
				c.Fatal("missing stack or cause")
			}
			obj.Set("stack", "<stack>")
			if obj.Field("cause") == jsonx.Undefined {
				obj.Delete("cause")
			}
			if name == "cause object" {
				break
			}
		}
		c.Check(got, nil)
	})
}

type capture struct {
	t     testing.TB
	calls *jsonx.Array
}

func (s capture) add(kind string, d contracts.PerformanceDimensions) *jsonx.Object {
	if _, err := time.Parse("2006-01-02T15", d.Hour); err != nil {
		s.t.Fatal(err)
	}
	o := jsonx.NewObject(jsonx.M("keyId", d.KeyID), jsonx.M("model", d.Model), jsonx.M("upstream", d.Upstream), jsonx.M("operation", string(d.Operation)), jsonx.M("runtimeLocation", d.RuntimeLocation), jsonx.M("hour", "<hour>"))
	s.calls.Append(jsonx.NewArray(kind, o))
	return o
}
func (s capture) RecordNeutral(_ context.Context, d contracts.PerformanceDimensions) error {
	s.add("neutral", d)
	return nil
}
func (s capture) RecordZeroOutputError(_ context.Context, d contracts.PerformanceDimensions) error {
	s.add("zero", d)
	return nil
}
func (s capture) RecordSample(_ context.Context, sample contracts.PerformanceSample) error {
	o := s.add("sample", sample.PerformanceDimensions)
	o.Set("ttftMs", jsonx.Float(sample.TTFTMS))
	if sample.TPOTUS != nil {
		o.Set("tpotUs", jsonx.Float(*sample.TPOTUS))
	}
	o.Set("success", sample.Success)
	return nil
}
func TestPerformance(t *testing.T) {
	input := func(op contracts.PerformanceOperation, failed bool, ttft, first *float64, tokens, end float64) PerformanceInput {
		return PerformanceInput{contracts.PerformanceMetricsContext{KeyID: "k", Model: "m", Upstream: "u", Operation: op, RuntimeLocation: "loc"}, failed, ttft, first, tokens, end}
	}
	cases := map[string]PerformanceInput{
		"chat 2 tokens with tpot":                         input("chat", false, new(120.), new(100.), 2, 300),
		"chat 1 token no tpot":                            input("chat", true, new(50.), new(100.), 1, 300),
		"chat 0 tokens success -> neutral":                input("chat", false, nil, nil, 0, 300),
		"chat 0 tokens failed -> zero error":              input("chat", true, new(10.), new(100.), 0, 300),
		"chat failed with output tokens -> sample failed": input("chat", true, new(10.), new(100.), 3, 400),
		"chat null ttft success -> neutral":               input("chat", false, nil, new(100.), 2, 300),
		"chat null first token failed -> zero error":      input("chat", true, new(10.), nil, 2, 300),
		"non-chat op -> neutral":                          input("embeddings", false, new(10.), new(100.), 2, 300),
		"non-chat op failed -> zero error":                input("rerank", true, new(10.), new(100.), 2, 300),
		"two tokens zero interval":                        input("chat", false, new(0.), new(100.), 2, 100),
		"rounding .5 up":                                  input("chat", false, new(5.), new(0.), 3, 0.999),
		"negative output tokens throws":                   input("chat", false, nil, nil, -1, 300),
	}
	testvec.RunFile(t, "../common/testdata/vectors/performance.json", testvec.Options{}, func(c *testvec.Case) {
		in, ok := cases[c.Field("name").(string)]
		if !ok {
			c.Fatal("missing input")
		}
		recorder := capture{c, jsonx.NewArray()}
		err := PersistPerformanceSample(t.Context(), recorder, in)
		got := jsonx.NewObject(jsonx.M("calls", recorder.calls))
		if err != nil {
			got.Set("error", jsonx.NewObject(jsonx.M("name", testvec.ErrorOf(err).Name), jsonx.M("message", err.Error())))
		}
		c.Check(got, nil)
	})
}
func TestRoundTime(t *testing.T) {
	for _, pair := range [][2]float64{{-0.5, math.Copysign(0, -1)}, {-1.5, -1}, {math.Nextafter(0.5, 0), 0}, {1.5, 2}} {
		if got := RoundTime(pair[0]); math.Float64bits(got) != math.Float64bits(pair[1]) {
			t.Errorf("%g rounds to %g", pair[0], got)
		}
	}
}
