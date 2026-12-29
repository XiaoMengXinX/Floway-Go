package geminigeneratecontent_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	gemini "github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
)

func TestUndefinedPartData(t *testing.T) {
	t.Parallel()
	part := jsonx.NewObject()
	part.Define("inlineData", jsonx.Undefined)
	if gemini.HasPartData(part) {
		t.Fatal("undefined inlineData counted as content")
	}
	part.Set("inlineData", nil)
	if !gemini.HasPartData(part) {
		t.Fatal("null inlineData must count as content")
	}
}

func TestLogprobsStringIteration(t *testing.T) {
	t.Parallel()
	lone := jsonx.FromUTF16([]uint16{0xd800})
	first := jsonx.NewObject(jsonx.M("chosenCandidates", jsonx.NewArray("a")))
	second := jsonx.NewObject(jsonx.M("chosenCandidates", "😀"+lone))
	second.Define("topCandidates", jsonx.Undefined)
	value, err := gemini.MergeLogprobsResult(first, second)
	if err != nil {
		t.Fatal(err)
	}
	merged := value.(*jsonx.Object)
	items, _ := merged.Array("chosenCandidates")
	if items.Len() != 3 || items.At(0) != "a" || items.At(1) != "😀" || items.At(2) != lone || merged.Has("topCandidates") {
		t.Fatalf("unexpected logprobs: %v", merged)
	}
}

func TestAppendSpreadsNonObjectParts(t *testing.T) {
	t.Parallel()
	for input, want := range map[string]string{
		`"ab"`:                             `{"0":"a","1":"b"}`,
		`[1,2]`:                            `{"0":1,"1":2}`,
		`1.0`:                              `{"rawJSON":"1.0"}`,
		`1`:                                `{}`,
		`true`:                             `{}`,
		`null`:                             `{}`,
		`{"a":1}`:                          `{"a":1}`,
		`{"text":"a","__proto__":{"x":1}}`: `{"text":"a","__proto__":{"x":1}}`,
	} {
		t.Run(input, func(t *testing.T) {
			t.Parallel()
			value, err := jsonx.Parse(input)
			if err != nil {
				t.Fatal(err)
			}
			list := gemini.NewPartList(jsonx.NewArray())
			index, err := list.Append(value)
			if err != nil {
				t.Fatal(err)
			}
			if index != 0 || list.Array().Len() != 1 {
				t.Fatalf("got index %d and %d parts", index, list.Array().Len())
			}
			part, _ := list.Array().At(0).(*jsonx.Object)
			if got := common.JSONText(part); got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		})
	}
	// A null part after plain text is read for its text, as in JavaScript.
	list := gemini.NewPartList(jsonx.NewArray())
	if _, err := list.Append(jsonx.NewObject(jsonx.M("text", "a"))); err != nil {
		t.Fatal(err)
	}
	if _, err := list.Append(nil); err == nil || err.Error() != "Cannot read properties of null (reading 'text')" {
		t.Errorf("got error %v", err)
	}
}
