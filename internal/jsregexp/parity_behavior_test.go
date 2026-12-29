package jsregexp

import (
	"testing"
)

func TestUnnamedGroupLookup(t *testing.T) {
	re, err := Compile("(a)", "")
	if err != nil {
		t.Fatal(err)
	}
	m, err := re.Exec(t.Context(), "a", 0)
	if err != nil || m == nil {
		t.Fatal(err)
	}
	if _, ok := m.Named(""); ok {
		t.Fatal("anonymous group returned by name")
	}
}
