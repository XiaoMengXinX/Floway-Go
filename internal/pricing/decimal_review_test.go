package pricing

import (
	"math/big"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestDecimalRejectsNonStringMagnitudes(t *testing.T) {
	parse := func(s string) jsonx.Value {
		v, err := jsonx.Parse(s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	zeroInputs := []jsonx.Value{parse(`[0]`), parse(`["0"]`), parse(`["-0"]`), parse(`[[0]]`), []byte{0}, new(big.Int)}
	for _, input := range zeroInputs {
		_, err := ParseDecimalString(input, "decimal")
		if err == nil || err.Error() != "value.startsWith is not a function" {
			t.Fatalf("%#v: got %v", input, err)
		}
	}
	for _, input := range []jsonx.Value{parse(`["+1"]`), parse(`["+0.5"]`)} {
		_, err := ParseDecimalString(input, "decimal")
		if err == nil || err.Error() != "[big.js] Invalid number" {
			t.Fatalf("%#v: got %v", input, err)
		}
	}
	obj := jsonx.NewObject(jsonx.M("length", jsonx.Int(0)))
	if _, err := ParseDecimalString(obj, "decimal"); err == nil || !strings.Contains(err.Error(), "at most 512 characters") {
		t.Fatalf("length object: %v", err)
	}
	if _, err := ParseDecimalString((*jsonx.Object)(nil), "decimal"); err == nil || err.Error() != "Cannot read properties of null (reading 'length')" {
		t.Fatalf("typed nil: %v", err)
	}
}

func TestDecimalLengthRelationalCoercion(t *testing.T) {
	cases := []struct {
		value   string
		wantSub string
	}{
		{`{"length":[600]}`, "at most 512 characters"},
		{`{"length":["600"]}`, "at most 512 characters"},
		{`{"length":[" 600 "]}`, "at most 512 characters"},
		{`{"length":{"toString":"x"}}`, "Cannot convert object to primitive value"},
		{`{"length":[{"toString":"x"}]}`, "Cannot convert object to primitive value"},
	}
	for _, tc := range cases {
		v, err := jsonx.Parse(tc.value)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseDecimalString(v, "decimal"); err == nil || !strings.Contains(err.Error(), tc.wantSub) {
			t.Fatalf("%s: got %v", tc.value, err)
		}
	}
	for _, raw := range []string{"0", "600"} {
		value, err := jsonx.RawNumber(raw)
		if err != nil {
			t.Fatal(err)
		}
		obj := jsonx.NewObject(jsonx.M("length", value))
		if _, err := ParseDecimalString(obj, "decimal"); err == nil || err.Error() != "Cannot convert object to primitive value" {
			t.Fatalf("raw length %s: got %v", raw, err)
		}
	}
}

func TestDecimalValidatesBeforeNonStringSignChecks(t *testing.T) {
	cases := []struct {
		value   string
		wantSub string
	}{
		{`["0e401"]`, "exponent must be between -400 and 400"},
		{`["-0e401"]`, "exponent must be between -400 and 400"},
		{`["+0.0e401"]`, "exponent must be between -400 and 400"},
		{`["+1e401"]`, "exponent must be between -400 and 400"},
		{`["+1e-401"]`, "exponent must be between -400 and 400"},
		{`["+1e400"]`, "exceeds the supported 400-digit integer or 400-digit scale"},
		{`["+` + "1" + strings.Repeat("0", 400) + `"]`, "exceeds the supported 400-digit integer or 400-digit scale"},
		{`["+1.` + strings.Repeat("2", 100) + `"]`, "must have at most 100 significant digits"},
	}
	for _, tc := range cases {
		v, err := jsonx.Parse(tc.value)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseDecimalString(v, "decimal"); err == nil || !strings.Contains(err.Error(), tc.wantSub) {
			t.Fatalf("%s: got %v", tc.value, err)
		}
	}
	v, err := jsonx.Parse(`["+0"]`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseDecimalString(v, "decimal"); err == nil || err.Error() != "value.startsWith is not a function" {
		t.Fatalf("plus zero: got %v", err)
	}
}

func TestDecimalTypedNilObject(t *testing.T) {
	if _, err := ParseNonNegativeDecimalString((*jsonx.Object)(nil), "decimal"); err == nil || err.Error() != "decimal must be a decimal string: null" {
		t.Fatalf("get error: %v", err)
	}
}
