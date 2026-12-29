package roundtrip

import (
	"context"
	"errors"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

// LazySchema says which fields of a native turn may hold LazyText. It has the
// shape of the turn; everything else must be a string.
type LazySchema struct {
	Text   bool // the value itself
	Fields []LazySchemaField
	Items  *LazySchema // the elements of an array
}

// LazySchemaField describes a member of an object.
type LazySchemaField struct {
	Name   string
	Schema *LazySchema
}

func (s *LazySchema) field(name string) *LazySchema {
	if s != nil {
		for _, field := range s.Fields {
			if field.Name == name {
				return field.Schema
			}
		}
	}
	return nil
}

func (s *LazySchema) items() *LazySchema {
	if s == nil {
		return nil
	}
	return s.Items
}

var lazyText = &LazySchema{Text: true}

func lazyFields(fields ...LazySchemaField) *LazySchema { return &LazySchema{Fields: fields} }

var (
	anthropicMessagesLazySchema = lazyFields(
		LazySchemaField{"content", &LazySchema{Text: true, Items: lazyFields(
			LazySchemaField{"text", lazyText}, LazySchemaField{"thinking", lazyText},
		)}},
	)
	geminiGenerateContentLazySchema = &LazySchema{Items: lazyFields(
		LazySchemaField{"parts", &LazySchema{Items: lazyFields(
			LazySchemaField{"text", lazyText},
			LazySchemaField{"inlineData", lazyFields(LazySchemaField{"data", lazyText})},
		)}},
	)}
	openaiChatCompletionsLazySchema = lazyFields(
		LazySchemaField{"content", &LazySchema{Text: true, Items: lazyFields(
			LazySchemaField{"text", lazyText}, LazySchemaField{"refusal", lazyText},
		)}},
		LazySchemaField{"refusal", lazyText},
		LazySchemaField{"reasoning", lazyText},
		LazySchemaField{"reasoning_text", lazyText},
		LazySchemaField{"reasoning_content", lazyText},
		LazySchemaField{"tool_calls", &LazySchema{Items: lazyFields(
			LazySchemaField{"custom", lazyFields(LazySchemaField{"input", lazyText})},
		)}},
	)
	openaiResponsesLazySchema = &LazySchema{Items: lazyFields(
		LazySchemaField{"content", &LazySchema{Text: true, Items: lazyFields(
			LazySchemaField{"text", lazyText}, LazySchemaField{"refusal", lazyText},
		)}},
		LazySchemaField{"summary", &LazySchema{Items: lazyFields(LazySchemaField{"text", lazyText})}},
		LazySchemaField{"input", lazyText},
	)}
)

// LazySchemaOf returns the schema for turns of a protocol.
func LazySchemaOf(protocol Protocol) *LazySchema {
	switch protocol {
	case AnthropicMessages:
		return anthropicMessagesLazySchema
	case GeminiGenerateContent:
		return geminiGenerateContentLazySchema
	case OpenAIChatCompletions:
		return openaiChatCompletionsLazySchema
	case OpenAIResponses:
		return openaiResponsesLazySchema
	}
	return nil
}

var errMissingReference = errors.New("Authenticated assistant-turn sidecar restoration failed: missing-reference")

// restorer replaces references by the contents that they refer to.
type restorer struct {
	hashes   [][]byte // nil if the sidecar has none
	contents map[string]referencedContent
}

type referencedContent struct {
	text     string
	original jsonx.Value // the same as a string or LazyText
}

// restoreTurn restores the native turn of a protocol. candidates are the
// contents of the source turn: text values and objects. The error is
// errMissingReference if one of them is not what it was.
func restoreTurn(ctx context.Context, protocol Protocol, candidates []jsonx.Value, targetTurn jsonx.Value, hashes [][]byte, store jsonx.BlobStore, cache *jsonx.BlobCache) (jsonx.Value, error) {
	r := &restorer{hashes: hashes, contents: map[string]referencedContent{}}
	if hashes != nil {
		for _, candidate := range candidates {
			original := candidate
			if !jsonx.IsText(candidate) {
				text, err := jsonx.Encode(candidate)
				if err != nil || candidate == jsonx.Undefined {
					return nil, jsonx.TypeErrorf("Replay candidate is not JSON-serializable")
				}
				original = string(text)
			}
			text, err := jsonx.UnspillText(ctx, original, store, cache)
			if err != nil {
				return nil, err
			}
			r.contents[string(HashContent(text))] = referencedContent{text, original}
		}
	}
	return r.restore(targetTurn, LazySchemaOf(protocol))
}

func (r *restorer) restore(value jsonx.Value, schema *LazySchema) (jsonx.Value, error) {
	switch value := value.(type) {
	case *ContentReference:
		text, err := r.referencedText(value, value.Kind == TextField && schema != nil && schema.Text)
		if err != nil || value.Kind == TextField {
			return text, err
		}
		return shared.ParseJSONObject(text.(string), nil)
	case *jsonx.Array:
		restored := value.ShallowCopy()
		for i, item := range value.All() {
			item, err := r.restore(item, schema.items())
			if err != nil {
				return nil, err
			}
			restored.Set(i, item)
		}
		return restored, nil
	case *jsonx.Object:
		restored := value.ShallowCopy()
		for key, item := range value.All() {
			item, err := r.restore(item, schema.field(key))
			if err != nil {
				return nil, err
			}
			restored.Set(key, item)
		}
		return restored, nil
	}
	return value, nil
}

func (r *restorer) referencedText(reference *ContentReference, lazy bool) (jsonx.Value, error) {
	if r.hashes == nil {
		return nil, jsonx.TypeErrorf("Thin reference requires referenced contents")
	}
	parts := make([]jsonx.Value, 0, len(reference.Parts))
	for _, part := range reference.Parts {
		if part.HashIndex >= len(r.hashes) {
			return nil, jsonx.RangeErrorf("Referenced content hash index is out of bounds: %d", part.HashIndex)
		}
		content, ok := r.contents[string(r.hashes[part.HashIndex])]
		switch {
		case !ok:
			return nil, errMissingReference
		case !part.Whole:
			parts = append(parts, jsonx.Slice(content.text, part.Start, part.EndExclusive))
		case lazy:
			parts = append(parts, content.original)
		default:
			parts = append(parts, content.text)
		}
	}
	return jsonx.ConcatText(parts...), nil
}
