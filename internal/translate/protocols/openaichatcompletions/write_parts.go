package openaichatcompletions

import (
	"errors"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

type audioState struct {
	started bool
	pending roundtrip.Provenance
}

func (c *writeChoice) audioDelta(r ir.Write) error {
	path := r.Path[:6]
	state, ok := c.audio.Get(path)
	if !ok {
		return jsonx.TypeErrorf("ChatCompletions audio delta requires an audio part")
	}
	key := r.Path[7].(string)
	if key == "data" && c.writer.options.AudioMetadata == nil {
		return errors.New("ChatCompletions audio requires replay ID and expiry metadata")
	}
	var meta *jsonx.Object
	if key == "data" {
		meta = c.writer.options.AudioMetadata(c.index)
	}
	if state.started {
		return c.delta("audio", jsonx.NewObject(jsonx.M(key, r.Value)))
	}
	transcript, _ := c.writer.collector.Value(path.Join("audio", "transcript")).(string)
	if key == "transcript" {
		_, err := state.pending.Append(transcript, r.Value.(string), r.FragmentIDs)
		return err
	}

	audio := jsonx.NewObject(
		jsonx.M("id", meta.Field("id")),
		jsonx.M("expires_at", meta.Field("expires_at")),
		jsonx.M("data", r.Value),
		jsonx.M("transcript", transcript),
	)
	state.started = true
	state.pending = roundtrip.Provenance{}
	return c.delta("audio", audio)
}

func (c *writeChoice) endPart(path ir.Path) error {
	state, ok := c.audio.Get(path)
	if !ok {
		return nil
	}
	c.audio.Delete(path)
	transcript, ok := c.writer.collector.Value(path.Join("audio", "transcript")).(string)
	if state.started || !ok {
		return nil
	}
	err := state.pending.Replay(transcript, func(text string, ids []int) error {
		return c.writer.turns.Builder().AppendEmitted(c.textState("content"), text, ids)
	})
	if err != nil {
		return err
	}
	return c.delta("content", transcript)
}

func writeAnnotations(choice *jsonx.Object) (*jsonx.Array, error) {
	result := jsonx.NewArray()
	var parts []*jsonx.Object
	for _, v := range array(choice.Field("items")).All() {
		item := object(v)
		if item.Field("type") != "message" {
			continue
		}
		for _, raw := range array(item.Field("content")).All() {
			part := object(raw)
			if part.Field("type") == "text" {
				parts = append(parts, part)
			}
		}
	}
	var coordinates *shared.TextCoordinateIndex
	offset := 0
	for i, part := range parts {
		text, _ := part.String("text")
		if coordinates != nil {
			coordinates.Append(text)
		}
		for _, a := range array(part.Field("annotations")).All() {
			annotation := object(a)
			source := annotation.Field("source")
			span, ok := ir.CitationTextRange(annotation)
			if !ok || annotation.Field("source_kind") == "document" || !present(source) {
				continue
			}
			if coordinates == nil {
				// A citation can only refer to text through its own part.
				coordinates = shared.UTF16ToCodePoints("")
				for _, prior := range parts[:i+1] {
					value, _ := prior.String("text")
					coordinates.Append(value)
				}
			}
			span.Start += offset
			span.EndExclusive += offset
			start, end, err := coordinates.UTF16RangeToCodePoints(span)
			if err != nil {
				return nil, err
			}
			title := annotation.Field("source_label")
			if !present(title) {
				title = source
			}
			result.Append(typed("url_citation", jsonx.NewObject(
				jsonx.M("start_index", jsonx.Int(int64(start))),
				jsonx.M("end_index", jsonx.Int(int64(end))),
				jsonx.M("title", title),
				jsonx.M("url", source),
			)))
		}
		offset += jsonx.UTF16Len(text)
	}
	return result, nil
}
