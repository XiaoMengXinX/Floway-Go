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
	// NonCanonicalDataURLs selects "all" media or only "audio" for parsing.
	NonCanonicalDataURLs string
	// ToolResultText is the text of tool results.
	ToolResultText bool
}

func unspillTurns(ctx context.Context, turns []ir.Turn, store jsonx.BlobStore, options UnspillOptions) ([]ir.Turn, error) {
	var err error
	switch options.NonCanonicalDataURLs {
	case "audio":
		turns, err = unspillAudioDataURLs(ctx, turns, store)
	case "all":
		turns, err = unspillDataURLs(ctx, turns, store)
	}
	if err != nil {
		return nil, err
	}
	if options.ToolResultText {
		return unspillToolResults(ctx, turns, store)
	}
	return turns, nil
}

// Collect only audio fields, so other references to the same blob stay lazy.
func unspillAudioDataURLs(ctx context.Context, turns []ir.Turn, store jsonx.BlobStore) ([]ir.Turn, error) {
	var result []ir.Turn
	values := jsonx.NewArray()
	var destinations []*jsonx.Object
	for i, turn := range turns {
		if turn.Kind != ir.ClientTurn {
			continue
		}
		copied := false
		for j, item := range turn.Items {
			var key string
			switch {
			case item.Field("type") == "tool_result":
				key = "output"
			case item.Field("type") == "message" && item.Field("role") == "user":
				key = "content"
			default:
				continue
			}
			value := item.Field(key)
			if value == jsonx.Undefined && key == "output" {
				return nil, jsonx.TypeErrorf("Cannot read properties of undefined (reading 'some')")
			}
			parts, _ := value.(*jsonx.Array)
			var updated *jsonx.Array
			for k, v := range parts.All() {
				part, _ := v.(*jsonx.Object)
				if part.Field("type") != "audio" {
					continue
				}
				media, _ := part.Object("audio")
				source, _ := media.String("source_kind")
				if !isNonCanonicalDataURL(media, source) {
					continue
				}
				if !copied {
					if result == nil {
						result = slices.Clone(turns)
					}
					result[i].Items = slices.Clone(turn.Items)
					copied = true
				}
				if updated == nil {
					updated = parts.ShallowCopy()
					result[i].Items[j] = item.ShallowCopy()
					result[i].Items[j].Set(key, updated)
				}
				media = media.ShallowCopy()
				part = part.ShallowCopy()
				part.Set("audio", media)
				updated.Set(k, part)
				destinations = append(destinations, media)
				values.Append(media.Field(source))
			}
		}
	}
	if result == nil {
		return turns, nil
	}
	expanded, err := jsonx.UnspillAll(ctx, values, store, nil)
	if err != nil {
		return nil, err
	}
	for i, media := range destinations {
		source, _ := media.String("source_kind")
		media.Set(source, expanded.(*jsonx.Array).At(i))
	}
	return result, nil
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
