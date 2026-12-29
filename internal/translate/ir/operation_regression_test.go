package ir

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestChoiceHandlesAndArrayLength(t *testing.T) {
	b := NewBuilder()
	path := Path{"choices", "length"}
	if b.Collector().Value(path) != jsonx.Int(0) {
		t.Fatal("expected empty choices")
	}
	if err := b.Initialize(path, jsonx.Int(1)); err == nil || err.Error() != "output IR initialize requires an absent target" {
		t.Fatal(err)
	}
	if err := b.Initialize(ChoicePath(0), jsonx.NewObject(jsonx.M("items", jsonx.NewArray()))); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"output IR initialize requires an absent target", "output IR choice index is out of sequence: 1"} {
		if _, err := b.Choice(i); err == nil || err.Error() != want {
			t.Errorf("choice %d: %v", i, err)
		}
	}
}

func TestQueueReleasesHead(t *testing.T) {
	var q UnitQueue[*int]
	q.Enqueue(new(1))
	q.Enqueue(new(2))
	storage := q.units
	q.DropHead()
	if storage[0] != nil || *storage[1] != 2 {
		t.Fatal(storage)
	}
}
