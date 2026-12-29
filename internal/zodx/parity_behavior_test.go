package zodx

import (
	"math/big"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestOptionalComposition(t *testing.T) {
	schema := Object(F("x", Union(Optional(String()), Number())), F("y", Optional(Default(String(), "a"))))
	v, err := Parse(t.Context(), schema, jsonx.NewObject())
	if err != nil {
		t.Fatal(err)
	}
	o := v.(*jsonx.Object)
	if o.Has("x") || o.Field("y") != "a" {
		t.Fatal(o)
	}
}

func TestBigIntIssue(t *testing.T) {
	r, err := String().Run(t.Context(), big.NewInt(1))
	if err != nil || len(r.Issues) != 1 || r.Issues[0].Message != "Invalid input: expected string, received bigint" {
		t.Fatal(r, err)
	}
}
