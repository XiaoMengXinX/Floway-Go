package zodx_test

import (
	"errors"
	"math/big"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func TestStringOfRawNumberThrows(t *testing.T) {
	t.Parallel()
	raw, err := jsonx.RawNumber("1")
	if err != nil {
		t.Fatal(err)
	}
	if got := zodx.StringOf(jsonx.Float(5)); got != "5" {
		t.Errorf("number string %q", got)
	}
	if got := zodx.StringOf(jsonx.NewArray(jsonx.Float(1), jsonx.Float(2))); got != "1,2" {
		t.Errorf("array string %q", got)
	}
	if got := zodx.StringOf(jsonx.NewObject(jsonx.M("a", 1))); got != "[object Object]" {
		t.Errorf("object string %q", got)
	}
	if got := zodx.StringOf(big.NewInt(12)); got != "12" {
		t.Errorf("bigint string %q", got)
	}
	if got := zodx.StringOf([]byte("12")); got != "49,50" {
		t.Errorf("bytes string %q", got)
	}
	if text, err := zodx.ToString([]byte("5")); err != nil || text != "53" {
		t.Errorf("bytes ToString %q, %v", text, err)
	}
	for _, value := range []jsonx.Value{raw, jsonx.NewArray(raw)} {
		if _, err := zodx.ToString(value); err == nil || err.Error() != "Cannot convert object to primitive value" {
			t.Errorf("ToString(%v) error %v", value, err)
		} else {
			var typeErr *jsonx.TypeError
			if !errors.As(err, &typeErr) {
				t.Errorf("ToString(%v) error type %T", value, err)
			}
		}
		func() {
			defer func() {
				caught := recover()
				err, ok := caught.(*jsonx.TypeError)
				if !ok || err.Error() != "Cannot convert object to primitive value" {
					t.Errorf("StringOf(%v) panic %v", value, caught)
				}
			}()
			zodx.StringOf(value)
		}()
	}
}
