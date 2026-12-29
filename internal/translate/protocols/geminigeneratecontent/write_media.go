package geminigeneratecontent

import (
	"cmp"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

const defaultBinaryMediaType = "application/octet-stream"

func wireText(text jsonx.Value) *jsonx.Object { return jsonx.NewObject(jsonx.M("text", text)) }

func inlineBlob(data, mime jsonx.Value) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("inlineData", jsonx.NewObject(jsonx.M("mimeType", mime), jsonx.M("data", data))))
}

func dataURLPart(value jsonx.Value) (*jsonx.Object, error) {
	url, err := shared.ParseDataURL(value)
	if err != nil {
		return nil, err
	}
	return inlineBlob(url.Data, cmp.Or(url.MediaType, defaultBinaryMediaType)), nil
}

func mediaPart(value jsonx.Value) (*jsonx.Object, error) {
	media, err := common.ReadableObject(value, "source_kind")
	if err != nil {
		return nil, err
	}
	switch kind := media.Field("source_kind"); kind {
	case "url", "data":
		text := media.Field(kind.(string))
		if !jsonx.IsText(text) {
			value, err := common.ReadableObject(text, "chunks")
			if err != nil {
				return nil, err
			}
			if _, err := common.ReadableObject(value.Field("chunks"), "0"); err != nil {
				return nil, err
			}
		}
		if shared.IsDataURL(text) {
			return dataURLPart(text)
		}
		if kind == "url" {
			return jsonx.NewObject(jsonx.M("fileData", jsonx.NewObject(jsonx.M("mimeType", media.Field("media_type")), jsonx.M("fileUri", text)))), nil
		}
		return inlineBlob(text, defaultBinaryMediaType), nil
	case "file":
		return nil, shared.NewInputError("Cannot translate a file id reference to Gemini GenerateContent; send the content inline or by URL.")
	}
	mime, ok := media.String("media_type")
	if !ok {
		mime = defaultBinaryMediaType
	}
	return inlineBlob(media.Field("data"), mime), nil
}

func documentParts(document *jsonx.Object) ([]jsonx.Value, error) {
	src, err := common.ReadableObject(document.Field("source"), "source_kind")
	if err != nil {
		return nil, err
	}
	var content []jsonx.Value
	switch src.Field("source_kind") {
	case "text":
		content = append(content, wireText(src.Field("text")))
	case "media":
		part, err := mediaPart(src.Field("media"))
		if err != nil {
			return nil, err
		}
		content = append(content, part)
	case "content":
		items, _ := src.Array("content")
		for _, v := range items.All() {
			item := v.(*jsonx.Object)
			if item.Field("type") == "text" {
				content = append(content, wireText(item.Field("text")))
				continue
			}
			media, err := shared.DocumentImage(item)
			if err != nil {
				return nil, err
			}
			part, err := mediaPart(media)
			if err != nil {
				return nil, err
			}
			content = append(content, part)
		}
	}
	opening, err := shared.DocumentOpening(document)
	if err != nil {
		return nil, err
	}
	parts := []jsonx.Value{wireText(opening)}
	parts = append(parts, content...)
	return append(parts, wireText(shared.DocumentCloseTag)), nil
}

func userMessageParts(item *jsonx.Object) ([]jsonx.Value, error) {
	content, _ := item.Array("content")
	var parts []jsonx.Value
	for _, value := range content.All() {
		part, err := common.ReadableObject(value, "type")
		if err != nil {
			return nil, err
		}
		kind, _ := part.String("type")
		switch kind {
		case "text":
			parts = append(parts, wireText(part.Field("text")))
		case "document":
			doc, _ := part.Object("document")
			blocks, err := documentParts(doc)
			if err != nil {
				return nil, err
			}
			parts = append(parts, blocks...)
		case "audio":
			audio, err := common.ReadableObject(part.Field("audio"), "media_type")
			if err != nil {
				return nil, err
			}
			mime := audio.Field("media_type")
			if _, ok := mime.(common.NativeFunction); ok {
				mime = jsonx.Undefined
			}
			parts = append(parts, inlineBlob(audio.Field("data"), mime))
		case "image", "file":
			block, err := mediaPart(part.Field(kind))
			if err != nil {
				return nil, err
			}
			parts = append(parts, block)
		}
	}
	if len(parts) == 0 {
		parts = append(parts, wireText(""))
	}
	return parts, nil
}

func wrapFunctionResponseText(text jsonx.Value, isError bool) (*jsonx.Object, error) {
	if jsonx.IsLazyText(text) {
		return nil, jsonx.TypeErrorf("Gemini functionResponse tool output contains spilled LazyText; unspill before writing")
	}
	key := "output"
	if isError {
		key = "error"
	}
	value, _ := jsonx.Parse(text.(string))
	if obj, ok := value.(*jsonx.Object); ok {
		if !isError || obj.Has("error") {
			return obj, nil
		}
		text = obj
	}
	return jsonx.NewObject(jsonx.M(key, text)), nil
}

type resultParts struct {
	order    int
	response *jsonx.Object
	lifted   []jsonx.Value
}

func buildToolResult(item *jsonx.Object, call MatchedCall) (resultParts, error) {
	result := resultParts{order: call.Order}
	response := jsonx.NewObject()
	if call.WireID != nil {
		response.Set("id", call.WireID)
	}
	response.Set("name", call.Name)
	text := item.Field("output")
	inline := jsonx.NewArray()
	if output, ok := text.(*jsonx.Array); ok {
		var texts []jsonx.Value
		lifted := map[string]bool{}
		for _, v := range output.All() {
			part := v.(*jsonx.Object)
			kind, _ := part.String("type")
			switch kind {
			case "text":
				texts = append(texts, part.Field("text"))
			case "document":
				doc, _ := part.Object("document")
				blocks, err := documentParts(doc)
				if err != nil {
					return result, err
				}
				result.lifted = append(result.lifted, blocks...)
				lifted[kind] = true
			case "image", "file":
				block, err := mediaPart(part.Field(kind))
				if err != nil {
					return result, err
				}
				if block.Has("inlineData") {
					inline.Append(block)
				} else {
					result.lifted = append(result.lifted, block)
					lifted[kind] = true
				}
			}
		}
		var err error
		text, err = shared.JoinText(texts...)
		if err != nil {
			return result, err
		}
		if len(lifted) > 0 {
			noun, verb := "Attachments", "are"
			if len(lifted) == 1 {
				verb = "is"
				switch {
				case lifted["document"]:
					noun = "Document output"
				case lifted["image"]:
					noun = "Image output"
				case lifted["file"]:
					noun = "File output"
				}
			}
			label, err := common.ToString(call.Name)
			if err != nil {
				return result, err
			}
			if call.WireID != nil {
				label, err = common.ToString(call.WireID)
				if err != nil {
					return result, err
				}
			}
			result.lifted = append([]jsonx.Value{wireText(noun + " from tool call " + label + ":")}, result.lifted...)
			if !jsonx.IsTextNonEmpty(text) {
				text = noun + " " + verb + " attached in the following user content."
			}
		}
	}
	wrapped, err := wrapFunctionResponseText(text, item.Field("is_error") == true)
	if err != nil {
		return result, err
	}
	response.Set("response", wrapped)
	if inline.Len() > 0 {
		response.Set("parts", inline)
	}
	result.response = jsonx.NewObject(jsonx.M("functionResponse", response))
	return result, nil
}
