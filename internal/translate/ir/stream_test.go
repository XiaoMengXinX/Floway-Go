package ir_test

import (
	"errors"
	"iter"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
)

// source yields records and then err, and reports how far it was read and
// whether it was closed.
func source(records []ir.Record, err error, pulled *int, closed *bool) iter.Seq2[ir.Record, error] {
	return func(yield func(ir.Record, error) bool) {
		defer func() { *closed = true }()
		for _, record := range records {
			*pulled++
			if !yield(record, nil) {
				return
			}
		}
		if err != nil {
			yield(nil, err)
		}
	}
}

func TestConsumeIsLazyAndClosesItsSource(t *testing.T) {
	t.Parallel()
	pulled, closed := 0, false
	_, records := ir.Consume(source([]ir.Record{ir.Ping{}, ir.Start{}, ir.Ping{}}, nil, &pulled, &closed))
	if pulled != 0 {
		t.Fatal("the source was read before it was needed")
	}
	for range records {
		if pulled == 2 {
			break
		}
	}
	if pulled != 2 || !closed {
		t.Errorf("pulled %d records, closed = %v; want 2, true", pulled, closed)
	}
}

func TestConsumePassesErrorsThrough(t *testing.T) {
	t.Parallel()
	pulled, closed := 0, false
	failure := errors.New("connection lost")
	_, records := ir.Consume(source([]ir.Record{ir.Start{}}, failure, &pulled, &closed))
	var got error
	for _, err := range records {
		got = err
	}
	if got != failure || !closed {
		t.Errorf("got error %v, closed = %v", got, closed)
	}
}

func TestCollectorUnresolvedPartEndPath(t *testing.T) {
	t.Parallel()
	collector := ir.NewCollector()
	choice := jsonx.NewObject(jsonx.M("items", jsonx.NewArray(jsonx.NewObject(
		jsonx.M("type", "message"),
		jsonx.M("content", jsonx.NewArray(jsonx.NewObject(jsonx.M("type", "text"), jsonx.M("text", "")))),
	))))
	if _, err := collector.Apply(ir.Write{Kind: ir.Initialize, Path: ir.ChoicePath(0), Value: choice}); err != nil {
		t.Fatal(err)
	}
	if _, err := collector.Apply(ir.Write{Kind: ir.Assign, Path: ir.Path{"choices", 0, "items", 0, "type"}, Value: "bogus"}); err != nil {
		t.Fatal(err)
	}
	_, err := collector.Apply(ir.PartEnd{Choice: 0, Item: 0, Part: 0})
	if _, ok := errors.AsType[*jsonx.TypeError](err); !ok || err.Error() != `output IR part does not exist: ["choices",0,"items",0,"content",0]` {
		t.Fatalf("got %T %v", err, err)
	}
}
