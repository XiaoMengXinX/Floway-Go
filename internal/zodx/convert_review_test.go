package zodx

import (
	"math/big"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestToNumberBigIntAndNonPrimitive(t *testing.T) {
	if got := ToNumber(big.NewInt(5)); got != 5 {
		t.Fatal(got)
	}
	huge, _ := new(big.Int).SetString("123456789012345678901234567890", 10)
	if got := ToNumber(huge); got != 1.2345678901234568e+29 {
		t.Fatal(got)
	}
	for _, v := range []jsonx.Value{mustRawNumber(t), jsonx.NewObject(jsonx.M("toString", "x"))} {
		func() {
			defer func() {
				if e := recover(); e == nil || e.(error).Error() != "Cannot convert object to primitive value" {
					t.Fatalf("got %v", e)
				}
			}()
			_ = ToNumber(v)
		}()
	}
}

func mustRawNumber(t *testing.T) jsonx.Number {
	t.Helper()
	n, err := jsonx.RawNumber("1.0")
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTypedNilObjectCoercion(t *testing.T) {
	var nilObject *jsonx.Object
	if got := ToNumber(nilObject); got != 0 {
		t.Fatalf("ToNumber(nil object) = %v", got)
	}
	if got := StringOf(nilObject); got != "null" {
		t.Fatalf("StringOf(nil object) = %q", got)
	}
	if got := ToNumber(jsonx.NewArray(nilObject)); got != 0 {
		t.Fatalf("ToNumber([nil object]) = %v", got)
	}
}
