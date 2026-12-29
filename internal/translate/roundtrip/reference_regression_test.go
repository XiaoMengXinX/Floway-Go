package roundtrip

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestRootFieldPlacement(t *testing.T) {
	b := NewReferenceBuilder()
	f := b.NewEmittedField(TextField)
	if err := b.AppendEmitted(f, "abc", nil); err != nil {
		t.Fatal(err)
	}
	p, err := EmittedFieldPlacements("abc", f, nil)
	if err != nil || p[f.ID()] != (TextPlacement{EnclosingText: "abc"}) {
		t.Fatal(p, err)
	}
}

func TestReferenceCostAncestors(t *testing.T) {
	o := jsonx.NewObject(jsonx.M("a", true))
	a := jsonx.NewArray(o, o)
	if n, err := estimateLiteralCost(a); err != nil || n != 4 {
		t.Fatal(n, err)
	}
	o.Set("self", a)
	if _, err := estimateLiteralCost(o); err == nil || err.Error() != "JSON reference cost requires an acyclic value" {
		t.Fatal(err)
	}
}
