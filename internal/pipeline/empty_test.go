package pipeline

import "testing"

func TestEmptyDeclarations(t *testing.T) {
	if err := CarryResources(map[string]any{}, nil); err != nil {
		t.Fatal(err)
	}
	if v, err := (Headers{}).GetAll("x"); err != nil || v == nil || len(v) != 0 {
		t.Fatal(v, err)
	}
}
