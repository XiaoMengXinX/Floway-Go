package composition_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
)

func TestToolResultOutputBeforeCallMatching(t *testing.T) {
	t.Parallel()
	const notArray = "item.output.some is not a function"
	for _, tc := range []struct {
		output jsonx.Value
		want   string
	}{
		{jsonx.Int(1), notArray},
		{false, notArray},
		{jsonx.NewObject(), notArray},
		{nil, "Cannot read properties of null (reading 'some')"},
		{jsonx.Undefined, "Cannot read properties of undefined (reading 'some')"},
		{jsonx.NewArray(nil), "Cannot read properties of null (reading 'type')"},
		{jsonx.NewArray(), ""},
		{"hi", ""},
	} {
		item := parse(`{"type":"tool_result","call_id":"t"}`)
		item.Set("output", tc.output)
		turns := []ir.Turn{{Kind: ir.ClientTurn, Items: []*jsonx.Object{item}}}
		got, err := composition.UnspillTurns(t.Context(), turns, nil, composition.UnspillOptions{
			NonCanonicalDataURLs: "all", ToolResultText: true,
		})
		if tc.want == "" {
			if err != nil || got[0].Items[0] != item {
				t.Errorf("output %v: got %v, %v", tc.output, got, err)
			}
		} else if _, ok := errors.AsType[*jsonx.TypeError](err); !ok || err.Error() != tc.want {
			t.Errorf("output %v: got %v, want TypeError %q", tc.output, err, tc.want)
		}
	}
}

type delayedStore struct {
	jsonx.BlobStore
	release chan struct{}
}

func (s delayedStore) Get(_ context.Context, key string) ([]byte, error) {
	if key == "slow" {
		<-s.release
	}
	return nil, errors.New(key)
}

func TestToolResultFirstFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := delayedStore{release: make(chan struct{})}
		defer close(store.release)
		turn := ir.Turn{Kind: ir.ClientTurn}
		for _, key := range []string{"slow", "fast"} {
			text := jsonx.NewText(jsonx.BlobChunk(jsonx.BlobRef{FileKey: key, Encoding: jsonx.BlobUTF8, RawByteLength: 1, TextByteLength: 1}))
			turn.Items = append(turn.Items, jsonx.NewObject(jsonx.M("type", "tool_result"), jsonx.M("output", text)))
		}
		result := make(chan error, 1)
		go func() {
			_, err := composition.UnspillTurns(t.Context(), []ir.Turn{turn}, store, composition.UnspillOptions{ToolResultText: true})
			result <- err
		}()
		synctest.Wait()
		select {
		case err := <-result:
			if err == nil || err.Error() != "Failed to read external lazy-text blob: fast" {
				t.Fatal(err)
			}
		default:
			t.Fatal("still waiting for slow blob")
		}
	})
}
