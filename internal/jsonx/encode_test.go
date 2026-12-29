package jsonx

import (
	"strings"
	"testing"
)

func TestEncodeTypedNilContainersAsNull(t *testing.T) {
	var object *Object
	var array *Array
	for _, value := range []Value{object, array} {
		got, err := Encode(value)
		if err != nil || string(got) != "null" {
			t.Fatalf("Encode(%#v) = %q, %v", value, got, err)
		}
	}
}

func TestEncodeChunksReadsCurrentMembers(t *testing.T) {
	text := strings.Repeat("q", 33000)
	obj := NewObject(M("a", text), M("b", Int(7)), M("c", nil))
	var out strings.Builder
	for chunk, err := range EncodeChunks(obj) {
		if err != nil {
			t.Fatal(err)
		}
		if out.Len() == 0 {
			obj.Delete("b")
			obj.Set("c", true)
			obj.Set("d", false)
		}
		out.Write(chunk)
	}
	if out.String() != `{"a":"`+text+`","c":true}` {
		t.Fatal("unexpected object members after mutation")
	}
}
