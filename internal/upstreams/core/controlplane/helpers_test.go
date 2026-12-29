package controlplane

import (
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func TestCloneValueGraph(t *testing.T) {
	item := jsonx.NewObject(jsonx.M("__proto__", jsonx.Int(1)))
	item.Define("u", jsonx.Undefined)
	in := jsonx.NewArray(item, item)
	item.Set("items", in)
	out := CloneValue(in).(*jsonx.Array)
	first := out.At(0).(*jsonx.Object)
	if first == item || first != out.At(1) || !first.Has("u") || first.Field("__proto__") != jsonx.Int(1) || first.Field("items") != out {
		t.Fatal("incorrect clone graph")
	}
}

func TestRecordEnvelopePreservesKeys(t *testing.T) {
	in := jsonx.NewObject(jsonx.M("id", "a"), jsonx.M("kind", "x"))
	for _, k := range []string{"config", "state", "other"} {
		in.Define(k, jsonx.Undefined)
	}
	parsed, err := zodx.Parse(t.Context(), UpstreamRecordEnvelope, in)
	if err != nil {
		t.Fatal(err)
	}
	if got := parsed.(*jsonx.Object).Keys(); !slices.Equal(got, in.Keys()) {
		t.Fatalf("keys %q, want %q", got, in.Keys())
	}
}
func TestCreateBodyNumericKeyOrder(t *testing.T) {
	reg, err := NewRegistry(&Registration{Kind: "custom", CreateBodyFields: []zodx.Field{zodx.F("0", zodx.String())}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = ValidateCreateUpstreamBody(t.Context(), reg, jsonx.NewObject(jsonx.M("kind", "custom"), jsonx.M("name", ""), jsonx.M("hue", jsonx.Int(30)), jsonx.M("0", true)))
	if err == nil || err.Error() != "Invalid input: expected string, received boolean" {
		t.Fatalf("first issue: %v", err)
	}
}

func TestNonJSONValues(t *testing.T) {
	if !IsRecord([]byte{1}) {
		t.Fatal("typed array is a record")
	}
	if got, err := UpstreamErrorMessage(jsonx.NewArray(jsonx.Undefined, "x")); err != nil || got != ",x" {
		t.Fatalf("message %q %v", got, err)
	}
}

func TestCloneValueRawNumber(t *testing.T) {
	raw, err := jsonx.RawNumber("1.0")
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []jsonx.Value{raw, jsonx.NewObject(jsonx.M("nested", raw))} {
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			CloneValue(input)
		}()
		cloneErr, ok := recovered.(cloneError)
		if !ok {
			t.Fatalf("got %v, want DataCloneError", recovered)
		}
		if cloneErr.ErrorName() != "DataCloneError" || cloneErr.Error() != "[object Object] could not be cloned." {
			t.Fatalf("got %s: %s", cloneErr.ErrorName(), cloneErr.Error())
		}
	}
}

func TestValidateCreateUpstreamBodyRawNumber(t *testing.T) {
	registry, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := jsonx.RawNumber("1.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateCreateUpstreamBody(t.Context(), registry, raw); err == nil || err.Error() != "kind must be one of: " {
		t.Fatalf("got %v, want kind must be one of: ", err)
	}
}

func TestCloneSharedBytes(t *testing.T) {
	data := []byte{1}
	copy := CloneValue(jsonx.NewObject(jsonx.M("a", data), jsonx.M("b", data))).(*jsonx.Object)
	copy.Field("a").([]byte)[0] = 2
	if copy.Field("b").([]byte)[0] != 2 || data[0] != 1 {
		t.Fatal("clone lost shared byte identity or mutated the source")
	}
}
