package host

import (
	"errors"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestPricingBindingsValueConversion(t *testing.T) {
	t.Parallel()
	bindings := pricingBindings()
	call := func(name string, args ...any) (any, error) {
		return bindings.Field(name).(callback)(t.Context(), args)
	}
	wantTypeError := func(err error, message string) {
		t.Helper()
		var typeErr *jsonx.TypeError
		if !errors.As(err, &typeErr) || err.Error() != message {
			t.Errorf("got %T %v, want TypeError %q", err, err, message)
		}
	}

	got, err := call("perMillionTokenRates", object("input_tokens", num(5)))
	if err != nil || asObject(got).Field("input_tokens") != "0.000005" {
		t.Errorf("perMillionTokenRates number: got %v, %v", got, err)
	}
	raw, err := jsonx.RawNumber("1")
	if err != nil {
		t.Fatal(err)
	}
	_, err = call("perMillionTokenRates", object("input_tokens", raw))
	wantTypeError(err, "Cannot convert object to primitive value")
	_, err = call("perMillionTokenRates", object("input_tokens", true))
	wantTypeError(err, "decimal dividend must be a decimal string: true")
	if got, err := call("perMillionTokenRates", true); err != nil || asObject(got).Len() != 0 {
		t.Errorf("perMillionTokenRates boolean: got %v, %v", got, err)
	}
	_, err = call("perMillionTokenRates")
	wantTypeError(err, "Cannot convert undefined or null to object")
	_, err = call("perMillionTokenRates", nil)
	wantTypeError(err, "Cannot convert undefined or null to object")

	_, err = call("decimalStringIsZero", num(0))
	wantTypeError(err, "value.startsWith is not a function")
	if got, err := call("perMillionTokenRates", object("input_tokens", []byte("5"))); err != nil || asObject(got).Field("input_tokens") != "0.000053" {
		t.Errorf("perMillionTokenRates bytes: got %v, %v", got, err)
	}
	_, err = call("parseDecimalString", true, "decimal")
	wantTypeError(err, "decimal must be a decimal string: true")
}
