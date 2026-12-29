package jsonx

import (
	"errors"
	"slices"
	"strconv"
	"testing"
)

func TestShallowCopyWithout(t *testing.T) {
	trap := errors.New("ownKeys")
	for _, src := range []*Object{NewObject(), NewInsertionOrderedObjectWithError(trap)} {
		src.Define("missing", Undefined)
		child := NewArray("part")
		src.Set("content", child)
		for i := range 24 {
			src.Set(strconv.Itoa(i*2), Int(int64(i)))
		}
		var sym Symbol
		src.SetSymbol(&sym, "original")
		original := src.Keys()
		dst := src.ShallowCopyWithout("4", "content2", "4", "20")
		dst.Set("3", true)
		dst.Set("12", false)
		if got, _ := dst.Symbol(&sym); got != "original" {
			t.Fatal(got)
		}
		dst.SetSymbol(&sym, "copy")
		want := src.ShallowCopy()
		want.Delete("4")
		want.Delete("20")
		want.Set("3", true)
		want.Set("12", false)
		if !slices.Equal(dst.Keys(), want.Keys()) || dst.enumerationError != src.enumerationError || dst.Field("content") != child || !dst.Has("missing") {
			t.Fatal(dst.Keys())
		}
		for k, v := range want.All() {
			if got, ok := dst.Get(k); !ok || got != v {
				t.Fatal(k, got)
			}
		}
		if got, _ := src.Symbol(&sym); got != "original" || !slices.Equal(src.Keys(), original) || src.Field("12") != Int(6) {
			t.Fatal("source changed")
		}
		if got, _ := dst.Symbol(&sym); got != "copy" {
			t.Fatal(got)
		}
	}
}
