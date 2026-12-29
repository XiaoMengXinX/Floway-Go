package geminigeneratecontent

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

type textRun struct {
	part      *ir.PartHandle
	logical   int
	index     *shared.TextCoordinateIndex
	citations *jsonx.Array
	seen      map[string]bool
}

func (r *textRun) ensureIndex() *shared.TextCoordinateIndex {
	if r.index == nil {
		r.index = shared.UTF8ToUTF16(r.part.Current("text").(string))
	}
	return r.index
}

func groundingChunkToCitation(chunk *jsonx.Object) (*jsonx.Object, error) {
	web, _ := chunk.Object("web")
	if uri, _ := web.String("uri"); uri != "" {
		return jsonx.NewObject(
			jsonx.M("type", "source_citation"),
			jsonx.M("source_kind", "url"),
			jsonx.M("source", uri),
			jsonx.M("source_label", web.Field("title")),
		), nil
	}
	context := chunk.Field("retrievedContext")
	if context == jsonx.Undefined {
		return nil, nil
	}
	doc, err := common.ReadableObject(context, "uri")
	if err != nil {
		return nil, err
	}
	uri, _ := doc.String("uri")
	text, _ := doc.String("text")
	if uri == "" && text == "" {
		return nil, nil
	}
	citation := jsonx.NewObject(
		jsonx.M("type", "source_citation"),
		jsonx.M("source_kind", "document"),
		jsonx.M("source_label", doc.Field("title")),
	)
	if page, ok := jsonx.ReadSafeInteger(doc.Field("pageNumber")); ok && page > 0 {
		citation.Set("source_page_range", jsonx.NewObject(
			jsonx.M("start_one_based", jsonx.Int(page)),
			jsonx.M("end_one_based_exclusive", jsonx.Int(page+1)),
		))
	}
	if uri != "" {
		citation.Set("source", uri)
	}
	if text != "" {
		citation.Set("source_text", text)
	}
	return citation, nil
}

type byteRange struct{ start, end int }

func readByteRange(segment *jsonx.Object) byteRange {
	start, ok := jsonx.ReadSafeInteger(segment.Field("startIndex"))
	if !ok && segment.Has("startIndex") {
		return byteRange{}
	}
	end, ok := jsonx.ReadSafeInteger(segment.Field("endIndex"))
	if !ok || end <= start {
		return byteRange{}
	}
	return byteRange{int(start), int(end)}
}

func (c *readChoice) resolveGroundingTarget(index jsonx.Value, span byteRange) (*textRun, int, error) {
	n, ok := jsonx.ReadSafeInteger(index)
	if !ok || n < 0 || len(c.runs) == 0 {
		return nil, 0, nil
	}
	if n != 0 {
		for _, run := range c.runs {
			if int(n) == run.logical {
				return run, 0, nil
			}
		}
		return nil, 0, nil
	}
	last := c.runs[len(c.runs)-1]
	if span.end <= span.start {
		return last, 0, nil
	}
	base := 0
	for _, run := range c.runs[:len(c.runs)-1] {
		length, err := run.ensureIndex().UTF8Length()
		if err != nil {
			return nil, 0, err
		}
		if span.start < base+length {
			return run, base, nil
		}
		base += length
	}
	return last, base, nil
}

func (c *readChoice) utf8ByteRangeToUTF16(run *textRun, base int, span byteRange) (*jsonx.Object, error) {
	if span.end <= span.start {
		return nil, nil
	}
	index := run.ensureIndex()
	length, err := index.UTF8Length()
	if err != nil {
		return nil, err
	}
	start, end := span.start-base, min(length, span.end-base)
	if span.end > base+length {
		message := "Clamping Gemini GenerateContent grounding range to streamed text"
		if end <= start {
			message = "Dropping Gemini GenerateContent grounding range outside streamed text"
		}
		c.reader.Logger.Warn(message, "choice", c.Index(), "startByte", span.start, "endByte", span.end, "availableBytes", base+length)
	}
	if end <= start {
		return nil, nil
	}
	converted, err := index.UTF8RangeToUTF16(start, end)
	if err != nil {
		return nil, err
	}
	return converted.Object(), nil
}

func (c *readChoice) applyGroundingMetadata(metadata *jsonx.Object) error {
	chunks, _ := metadata.Array("groundingChunks")
	if chunks.Len() == 0 {
		return nil
	}
	supports, err := iterable(metadata.Field("groundingSupports"), "")
	if err != nil {
		return err
	}
	var changed *textRun
	for _, v := range supports.All() {
		support, err := common.ReadableObject(v, "segment")
		if err != nil {
			return err
		}
		segment, _ := support.Object("segment")
		part, ok := segment.Get("partIndex")
		if !ok {
			part = jsonx.Int(0)
		}
		span := readByteRange(segment)
		run, base, err := c.resolveGroundingTarget(part, span)
		if err != nil {
			return err
		}
		if run == nil {
			continue
		}
		indices, err := iterable(support.Field("groundingChunkIndices"), "")
		if err != nil {
			return err
		}
		var outputRange *jsonx.Object
		computed := false
		for _, value := range indices.All() {
			n, ok := jsonx.ReadSafeInteger(value)
			if !ok || n < 0 || n >= int64(chunks.Len()) {
				continue
			}
			chunk, err := common.ReadableObject(chunks.At(int(n)), "web")
			if err != nil {
				return err
			}
			citation, err := groundingChunkToCitation(chunk)
			if err != nil {
				return err
			}
			if citation == nil {
				continue
			}
			if run.part.IsOpen() || run.citations != nil {
				if !computed {
					outputRange, err = c.utf8ByteRangeToUTF16(run, base, span)
					if err != nil {
						return err
					}
					computed = true
				}
				if outputRange != nil {
					citation.Set("output_text_range", outputRange)
				}
				key := common.JSONText(citation)
				if run.seen[key] {
					continue
				}
				if run.part.IsOpen() {
					if run.citations == nil {
						run.citations = jsonx.NewArray()
						run.seen = map[string]bool{}
					}
					run.citations.Append(citation)
					run.seen[key] = true
					changed = run
					continue
				}
			}
			c.reader.Logger.Warn("Dropping Gemini GenerateContent grounding citation for closed text part", "choice", c.Index(), "partIndex", part)
			break
		}
	}
	// A choice has at most one open text part.
	if changed != nil {
		return changed.part.Assign(ir.Path{"annotations"}, changed.citations.ShallowCopy())
	}
	return nil
}
