package composition

import (
	"context"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

// UnspillOptions say which LazyText a target must have as strings.
type UnspillOptions struct {
	// NonCanonicalDataURLs are data URLs that shared.ParseDataURL cannot parse as
	// they are.
	NonCanonicalDataURLs bool
	// ToolResultText is the text of tool results.
	ToolResultText bool
}

func unspillTurns(ctx context.Context, turns []ir.Turn, store jsonx.BlobStore, options UnspillOptions) ([]ir.Turn, error) {
	var err error
	if options.NonCanonicalDataURLs {
		if turns, err = unspillDataURLs(ctx, turns, store); err != nil {
			return nil, err
		}
	}
	if options.ToolResultText {
		return unspillToolResults(ctx, turns, store)
	}
	return turns, nil
}

// unspillDataURLs also looks into restored turns, whose native content may
// contain objects that look like IR media.
func unspillDataURLs(ctx context.Context, turns []ir.Turn, store jsonx.BlobStore) ([]ir.Turn, error) {
	contents := jsonx.NewArray()
	for _, turn := range turns {
		if turn.Kind == ir.RestoredTurn {
			contents.Append(turn.Restored.Turn)
			continue
		}
		items := jsonx.NewArray()
		for _, item := range turn.Items {
			items.Append(item)
		}
		contents.Append(items)
	}
	value, err := jsonx.UnspillFields(ctx, contents, store, isNonCanonicalDataURL)
	if err != nil || value == jsonx.Value(contents) {
		return turns, err
	}
	unspilled := slices.Clone(turns)
	for i, content := range value.(*jsonx.Array).All() {
		if content == contents.At(i) {
			continue
		}
		if turns[i].Kind == ir.RestoredTurn {
			unspilled[i].Restored = &ir.Restored{Turn: content, SourceCallIDs: turns[i].Restored.SourceCallIDs}
			continue
		}
		unspilled[i].Items = make([]*jsonx.Object, 0, len(turns[i].Items))
		for _, item := range content.(*jsonx.Array).All() {
			unspilled[i].Items = append(unspilled[i].Items, item.(*jsonx.Object))
		}
	}
	return unspilled, nil
}

func isNonCanonicalDataURL(parent *jsonx.Object, key string) bool {
	kind, _ := parent.String("source_kind")
	if !(kind == "url" && key == "url" || kind == "data" && key == "data") {
		return false
	}
	return shared.DataURLNeedsUnspill(parent.Field(key))
}

func unspillToolResults(ctx context.Context, turns []ir.Turn, store jsonx.BlobStore) ([]ir.Turn, error) {
	type slot struct{ turn, item int }
	var slots []slot
	unspilled := slices.Clone(turns)
	for i, turn := range turns {
		if turn.Kind != ir.ClientTurn {
			continue
		}
		copied := false
		for j, item := range turn.Items {
			if kind, _ := item.String("type"); kind != "tool_result" {
				continue
			}
			if !copied {
				unspilled[i].Items = slices.Clone(turn.Items)
				copied = true
			}
			slots = append(slots, slot{i, j})
		}
	}
	cache := &jsonx.BlobCache{}
	errs := make(chan error, len(slots))
	for _, slot := range slots {
		go func() {
			item := &unspilled[slot.turn].Items[slot.item]
			var err error
			*item, err = unspillToolResult(ctx, *item, store, cache)
			errs <- err
		}()
	}
	for range slots {
		if err := <-errs; err != nil {
			return nil, err
		}
	}
	return unspilled, nil
}

func unspillToolResult(ctx context.Context, item *jsonx.Object, store jsonx.BlobStore, cache *jsonx.BlobCache) (*jsonx.Object, error) {
	output := item.Field("output")
	switch parts := output.(type) {
	case string:
		return item, nil
	case jsonx.LazyText:
		text, err := jsonx.UnspillText(ctx, parts, store, cache)
		if err != nil {
			return nil, err
		}
		output = text
	case *jsonx.Array:
		// Media stay lazy, so only text parts are given to UnspillAll.
		texts := jsonx.NewArray()
		for _, part := range parts.All() {
			object, err := common.ReadableObject(part, "type")
			if err != nil {
				return nil, err
			}
			text := object.Field("text")
			if object.Field("type") != "text" || !jsonx.IsLazyText(text) {
				text = nil
			}
			texts.Append(text)
		}
		value, err := jsonx.UnspillAll(ctx, texts, store, cache)
		if err != nil || value == jsonx.Value(texts) {
			return item, err
		}
		unspilled := parts.ShallowCopy()
		for i, text := range value.(*jsonx.Array).All() {
			if text != texts.At(i) {
				part := parts.At(i).(*jsonx.Object).ShallowCopy()
				part.Set("text", text)
				unspilled.Set(i, part)
			}
		}
		output = unspilled
	default:
		if _, err := common.ReadableObject(output, "some"); err != nil {
			return nil, err
		}
		return nil, jsonx.TypeErrorf("item.output.some is not a function")
	}
	copied := item.ShallowCopy()
	copied.Set("output", output)
	return copied, nil
}
