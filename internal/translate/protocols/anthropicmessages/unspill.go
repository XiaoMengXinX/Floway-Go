package anthropicmessages

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Search results become JSON text during Read. Batch just those parts so
// their blob reads overlap and share a cache across messages.
func (source) UnspillLazyPayload(ctx context.Context, payload *jsonx.Object, store jsonx.BlobStore) (*jsonx.Object, error) {
	parts := jsonx.NewArray()
	mapSearchResults(payload, func(part *jsonx.Object) *jsonx.Object {
		parts.Append(part)
		return part
	})
	resolved, err := jsonx.UnspillAll(ctx, parts, store, nil)
	if err != nil {
		return nil, err
	}
	if resolved == parts {
		return payload, nil
	}
	i := 0
	return mapSearchResults(payload, func(*jsonx.Object) *jsonx.Object {
		part := resolved.(*jsonx.Array).At(i).(*jsonx.Object)
		i++
		return part
	}), nil
}

func mapSearchResults(payload *jsonx.Object, transform func(*jsonx.Object) *jsonx.Object) *jsonx.Object {
	return mapBlocks(payload, "messages", "role", "user", func(message *jsonx.Object) *jsonx.Object {
		return mapBlocks(message, "content", "type", "tool_result", func(block *jsonx.Object) *jsonx.Object {
			return mapBlocks(block, "content", "type", "search_result", transform)
		})
	})
}

func mapBlocks(parent *jsonx.Object, key, field, match string, transform func(*jsonx.Object) *jsonx.Object) *jsonx.Object {
	items, _ := parent.Array(key)
	out := items
	for i, value := range items.All() {
		item, _ := value.(*jsonx.Object)
		if item.Field(field) != match {
			continue
		}
		if updated := transform(item); updated != item {
			if out == items {
				out = items.ShallowCopy()
			}
			out.Set(i, updated)
		}
	}
	if out == items {
		return parent
	}
	copy := parent.ShallowCopy()
	copy.Set(key, out)
	return copy
}
