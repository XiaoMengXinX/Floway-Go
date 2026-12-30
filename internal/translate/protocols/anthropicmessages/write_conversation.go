package anthropicmessages

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func textBlock(text jsonx.Value) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("type", "text"), jsonx.M("text", text))
}

// conversation is a run of IR turns as messages and top-level system blocks.
type conversation struct{ messages, system []*jsonx.Object }

// writeConversation converts turns none of which are restored. System messages
// at the start of a leading run become top-level ones.
func writeConversation(turns []ir.Turn, leading bool) (*conversation, error) {
	c := &conversation{}
	hoisting := leading
	for _, turn := range turns {
		if turn.Kind == ir.AssistantTurn {
			hoisting = false
			blocks, err := assistantBlocks(turn.Items)
			if err != nil {
				return nil, err
			}
			if len(blocks) == 1 && blocks[0].Field("type") == "text" {
				nonempty, err := shared.IsTextNonEmpty(blocks[0].Field("text"))
				if err != nil {
					return nil, err
				}
				if !nonempty {
					c.addMessage("assistant", "")
					continue
				}
			}
			if len(blocks) > 0 {
				c.addMessage("assistant", arrayOf(blocks))
			}
			continue
		}
		var err error
		if hoisting, err = c.addClientTurn(turn.Items, hoisting); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func (c *conversation) addMessage(role string, content jsonx.Value) {
	c.messages = append(c.messages, jsonx.NewObject(jsonx.M("role", role), jsonx.M("content", content)))
}

// addClientTurn converts the items of a client turn. The API wants the results
// of all calls right after the assistant message, so they come first.
func (c *conversation) addClientTurn(items []*jsonx.Object, hoisting bool) (stillHoisting bool, err error) {
	type fragment struct {
		role   string
		blocks []*jsonx.Object
	}
	var results []*jsonx.Object
	var tail []*fragment
	for _, item := range items {
		kind, _ := item.String("type")
		role, _ := item.String("role")
		switch {
		case kind == "tool_result":
			hoisting = false
			content, err := toolResultContent(item.Field("output"))
			if err != nil {
				return false, err
			}
			result := jsonx.NewObject(
				jsonx.M("type", "tool_result"), jsonx.M("tool_use_id", item.Field("call_id")), jsonx.M("content", content),
			)
			if isError, _ := item.Bool("is_error"); isError {
				result.Set("is_error", true)
			}
			results = append(results, result)
		case kind == "instruction" || role != "user":
			blocks, err := systemBlocks(item)
			if err != nil {
				return false, err
			}
			if hoisting {
				c.system = append(c.system, blocks...)
			} else {
				tail = append(tail, &fragment{"system", blocks})
			}
			hoisting = hoisting && kind != "instruction"
		default:
			hoisting = false
			content, ok := item.Array("content")
			if !ok {
				text, ok := item.String("content")
				if !ok {
					return false, jsonx.TypeErrorf("item.content is not iterable")
				}
				content = stringItems(text)
			}
			blocks, err := partBlocks(content, false)
			if err != nil {
				return false, err
			}
			if len(blocks) == 0 {
				blocks = append(blocks, textBlock(""))
			}
			if n := len(tail); n > 0 && tail[n-1].role == "user" {
				tail[n-1].blocks = append(tail[n-1].blocks, blocks...)
			} else {
				tail = append(tail, &fragment{"user", blocks})
			}
		}
	}
	if len(results) > 0 {
		if len(tail) == 0 || tail[0].role != "user" {
			tail = append([]*fragment{{role: "user"}}, tail...)
		}
		tail[0].blocks = append(results, tail[0].blocks...)
	}
	for _, fragment := range tail {
		switch {
		case len(fragment.blocks) == 0:
			c.addMessage(fragment.role, "")
		case fragment.role == "user" && len(fragment.blocks) == 1 && fragment.blocks[0].Field("type") == "text":
			c.addMessage(fragment.role, fragment.blocks[0].Field("text"))
		default:
			c.addMessage(fragment.role, arrayOf(fragment.blocks))
		}
	}
	return hoisting, nil
}

func mappedContent(item *jsonx.Object, name string) (*jsonx.Array, error) {
	if content, ok := item.Array("content"); ok {
		return content, nil
	}
	if _, err := common.ReadableObject(item.Field("content"), "map"); err != nil {
		return nil, err
	}
	return nil, jsonx.TypeErrorf("%s.map is not a function", name)
}

func systemBlocks(item *jsonx.Object) ([]*jsonx.Object, error) {
	content, err := mappedContent(item, "content")
	if err != nil {
		return nil, err
	}
	blocks := make([]*jsonx.Object, 0, content.Len())
	for _, value := range content.All() {
		part, err := common.ReadableObject(value, "text")
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, textBlock(part.Field("text")))
	}
	return blocks, nil
}

func toolResultContent(output jsonx.Value) (jsonx.Value, error) {
	if jsonx.IsText(output) {
		return output, nil
	}
	parts, ok := output.(*jsonx.Array)
	if !ok {
		return nil, jsonx.TypeErrorf("output is not iterable")
	}
	blocks, err := partBlocks(parts, true)
	if err != nil {
		return nil, err
	}
	if len(blocks) == 0 {
		return "", nil
	}
	content := jsonx.NewArray()
	for _, block := range blocks {
		if block == nil {
			content.Append(jsonx.Undefined)
		} else {
			content.Append(block)
		}
	}
	return content, nil
}

// partBlocks converts the content of a user message or a tool result.
func partBlocks(parts *jsonx.Array, toolResult bool) ([]*jsonx.Object, error) {
	blocks := make([]*jsonx.Object, 0, parts.Len())
	for _, value := range parts.All() {
		part, err := common.ReadableObject(value, "type")
		if err != nil {
			return nil, err
		}
		var block *jsonx.Object
		kind := part.Field("type")
		if toolResult && kind != "audio" && kind != "text" && kind != "file" && kind != "document" {
			kind = "image"
		}
		switch kind {
		case "text":
			block = textBlock(part.Field("text"))
		case "image":
			block, err = imageBlock(part.Field("image"))
		case "file":
			var source jsonx.Value
			source, err = documentMediaSource(part.Field("file"))
			if source == jsonx.Undefined {
				if toolResult {
					blocks = append(blocks, nil)
					continue
				}
				return nil, jsonx.TypeErrorf("Cannot read properties of undefined (reading 'type')")
			}
			block = jsonx.NewObject(jsonx.M("type", "document"), jsonx.M("source", source))
		case "document":
			block, err = documentBlock(part.Field("document"))
		case "audio":
			audio, readErr := common.ReadableObject(part.Field("audio"), "media_type")
			if readErr != nil {
				return nil, readErr
			}
			if source := audio.Field("source_kind"); (source != "base64" && source != "url") || audio.Field("media_type") == jsonx.Undefined {
				return nil, shared.NewInputError("Cannot translate an audio part to Anthropic Messages.")
			}
			var mediaType string
			if mediaType, err = common.ToString(audio.Field("media_type")); err == nil {
				err = shared.NewInputError("Cannot translate an audio part of MIME type '" + mediaType + "' to Anthropic Messages.")
			}
		default:
			var kind string
			if kind, err = common.ToString(part.Field("type")); err == nil {
				err = shared.NewInputError("Invalid '" + kind + "' content part.")
			}
		}
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, block)
	}
	return blocks, nil
}

func imageBlock(media jsonx.Value) (*jsonx.Object, error) {
	source, err := imageSource(media)
	if err != nil {
		return nil, err
	}
	return jsonx.NewObject(jsonx.M("type", "image"), jsonx.M("source", source)), nil
}

func readableMedia(value jsonx.Value) (*jsonx.Object, error) {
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
	}
	return media, nil
}

func imageSource(value jsonx.Value) (jsonx.Value, error) {
	media, err := readableMedia(value)
	if err != nil {
		return nil, err
	}
	url := media.Field("url")
	if media.Field("source_kind") != "url" || shared.IsDataURL(url) {
		return nativeMediaSource(media)
	}
	if scheme := shared.URLScheme(url); scheme != "http" && scheme != "https" {
		shown := "<lazy-text>"
		if text, ok := url.(string); ok {
			shown = text
		}
		return nil, shared.NewInputError("Messages image input requires an http or https URL, got '" + shown + "'.")
	}
	return urlSource(url), nil
}

func documentMediaSource(value jsonx.Value) (jsonx.Value, error) {
	media, err := readableMedia(value)
	if err != nil {
		return nil, err
	}
	if url := media.Field("url"); media.Field("source_kind") == "url" && !shared.IsDataURL(url) {
		return urlSource(url), nil
	}
	return nativeMediaSource(media)
}

func urlSource(url jsonx.Value) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("type", "url"), jsonx.M("url", url))
}

// nativeMediaSource converts media other than a reference to a web page.
func nativeMediaSource(media *jsonx.Object) (jsonx.Value, error) {
	data, mediaType := media.Field("data"), present(media, "media_type")
	dataURL := jsonx.Undefined
	switch media.Field("source_kind") {
	case "file":
		return jsonx.NewObject(jsonx.M("type", "file"), jsonx.M("file_id", media.Field("file_id"))), nil
	case "url":
		dataURL = media.Field("url")
	case "data":
		mediaType = jsonx.Undefined
		if shared.IsDataURL(data) {
			dataURL = data
		}
	case "base64":
	default:
		return jsonx.Undefined, nil
	}
	if dataURL != jsonx.Undefined {
		parsed, err := shared.ParseDataURL(dataURL)
		if err != nil {
			return nil, err
		}
		data, mediaType = parsed.Data, jsonx.Undefined
		if parsed.MediaType != "" {
			mediaType = parsed.MediaType
		}
	}
	if mediaType == jsonx.Undefined {
		mediaType = "application/octet-stream"
	}
	return jsonx.NewObject(jsonx.M("type", "base64"), jsonx.M("media_type", mediaType), jsonx.M("data", data)), nil
}

func documentBlock(value jsonx.Value) (*jsonx.Object, error) {
	document, err := common.ReadableObject(value, "source")
	if err != nil {
		return nil, err
	}
	origin, err := common.ReadableObject(document.Field("source"), "source_kind")
	if err != nil {
		return nil, err
	}
	source := jsonx.Undefined
	switch origin.Field("source_kind") {
	case "text":
		source = jsonx.NewObject(
			jsonx.M("type", "text"), jsonx.M("media_type", origin.Field("media_type")), jsonx.M("data", origin.Field("text")),
		)
	case "media":
		if source, err = documentMediaSource(origin.Field("media")); err != nil {
			return nil, err
		}
	default:
		parts, err := mappedContent(origin, "source.content")
		if err != nil {
			return nil, err
		}
		content, err := documentContent(parts)
		if err != nil {
			return nil, err
		}
		source = jsonx.NewObject(jsonx.M("type", "content"), jsonx.M("content", content))
	}
	block := jsonx.NewObject()
	if source != jsonx.Undefined {
		block.Set("type", "document")
		block.Set("source", source)
	}
	copyMembers(block, document, "title", "context", "citations", "cache_control")
	return block, nil
}

func documentContent(parts *jsonx.Array) (*jsonx.Array, error) {
	content := jsonx.NewArray()
	for _, value := range parts.All() {
		part, err := common.ReadableObject(value, "type")
		if err != nil {
			return nil, err
		}
		if part.Field("type") == "text" {
			block := textBlock(part.Field("text"))
			copyMembers(block, part, "citations", "cache_control")
			content.Append(block)
			continue
		}
		block, err := imageBlock(part.Field("image"))
		if err != nil {
			return nil, err
		}
		copyMembers(block, part, "transformations", "cache_control")
		content.Append(block)
	}
	return content, nil
}

// copyMembers copies those of the members that from has.
func copyMembers(to, from *jsonx.Object, keys ...string) {
	for _, key := range keys {
		if value, ok := from.Get(key); ok {
			to.Set(key, value)
		}
	}
}

func assistantBlocks(items []*jsonx.Object) ([]*jsonx.Object, error) {
	var blocks []*jsonx.Object
	toolUse := func(item *jsonx.Object, input jsonx.Value) {
		blocks = append(blocks, jsonx.NewObject(
			jsonx.M("type", "tool_use"), jsonx.M("id", item.Field("call_id")), jsonx.M("name", item.Field("name")), jsonx.M("input", input),
		))
	}
	for _, item := range items {
		switch item.Field("type") {
		case "message":
			content, ok := item.Array("content")
			if !ok {
				if _, err := common.ReadableObject(item.Field("content"), "length"); err != nil {
					return nil, err
				}
				return nil, jsonx.TypeErrorf("item.content.map is not a function")
			}
			if content.Len() == 0 {
				blocks = append(blocks, textBlock(""))
			}
			for _, value := range content.All() {
				part, err := common.ReadableObject(value, "type")
				if err != nil {
					return nil, err
				}
				text := part.Field("text")
				if part.Field("type") == "refusal" {
					text = part.Field("refusal")
				}
				blocks = append(blocks, textBlock(text))
			}
		case "reasoning":
			if summary := item.Field("summary"); summary != jsonx.Undefined {
				thinking, err := joinSummary(summary)
				if err != nil {
					return nil, err
				}
				blocks = append(blocks, jsonx.NewObject(
					jsonx.M("type", "thinking"), jsonx.M("thinking", thinking), jsonx.M("signature", ""),
				))
			}
		case "function_call":
			toolUse(item, parseArguments(item.Field("arguments")))
		case "custom_tool_call":
			toolUse(item, jsonx.NewObject(jsonx.M("input", item.Field("input"))))
		}
	}
	return blocks, nil
}

func joinSummary(summary jsonx.Value) (jsonx.Value, error) {
	if text, ok := summary.(string); ok {
		return text, nil
	}
	if summary == nil {
		return nil, jsonx.TypeErrorf("item.summary is not iterable (cannot read property null)")
	}
	parts, ok := summary.(*jsonx.Array)
	if !ok {
		return nil, jsonx.TypeErrorf("Spread syntax requires ...iterable[Symbol.iterator] to be a function")
	}
	return shared.JoinText(parts.Items()...)
}

// parseArguments accepts any JSON root and preserves malformed input verbatim.
func parseArguments(arguments jsonx.Value) jsonx.Value {
	switch v := arguments.(type) {
	case string:
		if value, err := jsonx.Parse(v); err == nil {
			return value
		}
	case jsonx.Number, bool:
		return v
	}
	if arguments == jsonx.Undefined {
		return jsonx.NewObject()
	}
	return jsonx.NewObject(jsonx.M("raw_arguments", arguments))
}
