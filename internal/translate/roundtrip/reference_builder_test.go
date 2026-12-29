package roundtrip_test

import (
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

func TestReferenceBuilderWireFragments(t *testing.T) {
	t.Parallel()
	const mismatch = "Error output IR text and its original parts have different lengths"
	for _, tc := range []struct {
		fragment jsonx.Value
		text     string
		wantErr  string
	}{
		{jsonx.Undefined, "undefined", "Error Unknown ReferenceBuilder fragment 0"},
		{nil, "null", "TypeError Cannot read properties of null (reading 'length')"},
		{jsonx.Int(1), "1", mismatch},
		{false, "false", mismatch},
		{jsonx.NewObject(), "[object Object]", mismatch},
		{jsonx.NewArray("a"), "a", ""},
		{jsonx.NewArray("😀"), "😀", ""},
		{jsonx.NewObject(jsonx.M("length", jsonx.Int(1))), "[object Object]", ""},
	} {
		builder := roundtrip.NewReferenceBuilder()
		read := roundtrip.NewReadField(roundtrip.TextField)
		id, err := builder.AppendRead(read, tc.fragment)
		if err != nil || id != 0 || read.Text() != tc.text || !slices.Equal(read.FragmentIDs(), []int{0}) ||
			!slices.Equal(builder.Fragments(), []jsonx.Value{tc.fragment}) {
			t.Errorf("read %v: text %q, IDs %v, fragments %v, error %v", tc.fragment, read.Text(), read.FragmentIDs(), builder.Fragments(), err)
			continue
		}
		out := builder.NewEmittedField(roundtrip.TextField)
		got := ""
		if err := builder.AppendEmitted(out, "x", read.FragmentIDs()); err != nil {
			got = testvec.ErrorName(err) + " " + err.Error()
		}
		if got != tc.wantErr || out.Text() != "x" {
			t.Errorf("emit %v: text %q, error %q, want %q", tc.fragment, out.Text(), got, tc.wantErr)
		}
	}
}

func TestReferenceBuilderConversionFailure(t *testing.T) {
	t.Parallel()
	builder := roundtrip.NewReferenceBuilder()
	field := roundtrip.NewReadField(roundtrip.TextField)
	bad := jsonx.NewObject(jsonx.M("toString", "a"))
	_, err := builder.AppendRead(field, bad)
	if testvec.ErrorName(err) != "TypeError" || err.Error() != "Cannot convert object to primitive value" {
		t.Fatalf("conversion error = %v", err)
	}
	if field.Text() != "" || len(field.FragmentIDs()) != 0 || !slices.Equal(builder.Fragments(), []jsonx.Value{bad}) {
		t.Fatalf("text %q, IDs %v, fragments %v", field.Text(), field.FragmentIDs(), builder.Fragments())
	}
}
