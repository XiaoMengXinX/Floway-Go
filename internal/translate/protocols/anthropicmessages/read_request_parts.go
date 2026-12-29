package anthropicmessages

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func readSystem(system jsonx.Value) (*jsonx.Object, error) {
	if system == jsonx.Undefined {
		return nil, nil
	}
	parts, err := textParts(system)
	if err != nil || parts.Len() == 0 {
		return nil, err
	}
	return jsonx.NewObject(jsonx.M("type", "instruction"), jsonx.M("content", parts)), nil
}

func textParts(content jsonx.Value) (*jsonx.Array, error) {
	parts := jsonx.NewArray()
	if jsonx.IsText(content) {
		if jsonx.IsTextNonEmpty(content) {
			parts.Append(textBlock(content))
		}
		return parts, nil
	}
	blocks, ok := content.(*jsonx.Array)
	if !ok {
		if _, err := common.ReadableObject(content, "map"); err != nil {
			return nil, err
		}
		return nil, jsonx.TypeErrorf("content.map is not a function")
	}
	for _, value := range blocks.All() {
		block, err := common.ReadableObject(value, "type")
		if err != nil {
			return nil, err
		}
		if block.Field("type") != "text" {
			return nil, shared.NewInputError("Only text system content is supported.")
		}
		parts.Append(textBlock(block.Field("text")))
	}
	return parts, nil
}

func imageMedia(source *jsonx.Object) jsonx.Value {
	kind := source.Field("type")
	media := jsonx.NewObject(jsonx.M("source_kind", kind))
	switch kind {
	case "base64":
		copyMembers(media, source, "media_type", "data")
	case "url":
		copyMembers(media, source, "url")
	case "file":
		copyMembers(media, source, "file_id")
	default:
		return jsonx.Undefined
	}
	return media
}

func imagePart(block *jsonx.Object) (*jsonx.Object, error) {
	source, err := common.ReadableObject(block.Field("source"), "type")
	if err != nil {
		return nil, err
	}
	return jsonx.NewObject(jsonx.M("type", "image"), jsonx.M("image", imageMedia(source))), nil
}

func documentFromBlock(block *jsonx.Object) (*jsonx.Object, error) {
	source, err := common.ReadableObject(block.Field("source"), "type")
	if err != nil {
		return nil, err
	}
	converted := jsonx.Undefined
	switch source.Field("type") {
	case "text":
		converted = jsonx.NewObject(jsonx.M("source_kind", "text"),
			jsonx.M("media_type", source.Field("media_type")), jsonx.M("text", source.Field("data")))
	case "content":
		parts, err := readDocumentContent(source.Field("content"))
		if err != nil {
			return nil, err
		}
		converted = jsonx.NewObject(jsonx.M("source_kind", "content"), jsonx.M("content", parts))
	case "url", "file", "base64":
		media := imageMedia(source)
		if source.Field("type") == "url" {
			media.(*jsonx.Object).Set("media_type", "application/pdf")
		}
		converted = jsonx.NewObject(jsonx.M("source_kind", "media"), jsonx.M("media", media))
	}
	document := jsonx.NewObject(jsonx.M("source", converted))
	copyMembers(document, block, "title", "context", "citations", "cache_control")
	return document, nil
}

func readDocumentContent(content jsonx.Value) (*jsonx.Array, error) {
	if jsonx.IsText(content) {
		return jsonx.NewArray(textBlock(content)), nil
	}
	blocks, ok := content.(*jsonx.Array)
	if !ok {
		if _, err := common.ReadableObject(content, "map"); err != nil {
			return nil, err
		}
		return nil, jsonx.TypeErrorf("native.content.map is not a function")
	}
	parts := jsonx.NewArray()
	for _, value := range blocks.All() {
		block, err := common.ReadableObject(value, "cache_control")
		if err != nil {
			return nil, err
		}
		switch block.Field("type") {
		case "text":
			part := textBlock(block.Field("text"))
			copyMembers(part, block, "cache_control", "citations")
			parts.Append(part)
		case "image":
			part, err := imagePart(block)
			if err != nil {
				return nil, err
			}
			copyMembers(part, block, "cache_control", "transformations")
			parts.Append(part)
		default:
			kind, err := common.ToString(block.Field("type"))
			if err != nil {
				return nil, err
			}
			return nil, shared.NewInputError("'" + kind + "' document content block is not supported.")
		}
	}
	return parts, nil
}

// userContentPart returns nil for blocks that only tool results can carry.
func userContentPart(block *jsonx.Object) (*jsonx.Object, error) {
	switch block.Field("type") {
	case "text":
		return textBlock(block.Field("text")), nil
	case "image":
		return imagePart(block)
	case "document":
		document, err := documentFromBlock(block)
		if err != nil {
			return nil, err
		}
		return jsonx.NewObject(jsonx.M("type", "document"), jsonx.M("document", document)), nil
	}
	return nil, nil
}

func readToolOutput(content jsonx.Value) (jsonx.Value, error) {
	if content == jsonx.Undefined {
		return "", nil
	}
	if jsonx.IsText(content) {
		return content, nil
	}
	blocks, ok := content.(*jsonx.Array)
	if !ok {
		return nil, jsonx.TypeErrorf("block is not iterable")
	}
	parts := jsonx.NewArray()
	var searchResults []jsonx.Value
	flushSearch := func() {
		if len(searchResults) > 0 {
			parts.Append(textBlock(common.JSONText(jsonx.NewArray(searchResults...))))
			searchResults = nil
		}
	}
	for _, value := range blocks.All() {
		block, err := common.ReadableObject(value, "type")
		if err != nil {
			return nil, err
		}
		if block.Field("type") == "search_result" {
			searchResults = append(searchResults, value)
			continue
		}
		flushSearch()
		part, err := userContentPart(block)
		if err != nil {
			return nil, err
		}
		if part == nil {
			part = textBlock(common.JSONText(value))
		}
		parts.Append(part)
	}
	flushSearch()
	switch parts.Len() {
	case 0:
		return "", nil
	case 1:
		if part := parts.At(0).(*jsonx.Object); part.Field("type") == "text" {
			return part.Field("text"), nil
		}
	}
	return parts, nil
}
