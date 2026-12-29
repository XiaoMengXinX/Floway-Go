package geminigeneratecontent

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func groundingChunk(citation *jsonx.Object) *jsonx.Object {
	web := citation.Field("source_kind") == "url"
	uri := citation.Field("source")
	if !web && uri == nil {
		uri = jsonx.Undefined
	}
	details := jsonx.NewObject(jsonx.M("uri", uri), jsonx.M("title", nonNull(citation, "source_label")))
	if web {
		return jsonx.NewObject(jsonx.M("web", details))
	}
	page, _ := citation.Object("source_page_range")
	details.Set("text", citation.Field("source_text"))
	details.Set("pageNumber", page.Field("start_one_based"))
	return jsonx.NewObject(jsonx.M("retrievedContext", details))
}

func (c *writeChoice) grounding(choice *jsonx.Object, parts *jsonx.Array) (*jsonx.Object, error) {
	chunks, supports := jsonx.NewArray(), jsonx.NewArray()
	indexes := map[int]*shared.TextCoordinateIndex{}
	items, _ := choice.Array("items")
	for i, v := range items.All() {
		item := v.(*jsonx.Object)
		if item.Field("type") != "message" {
			continue
		}
		content, _ := item.Array("content")
		for j, p := range content.All() {
			part := p.(*jsonx.Object)
			if part.Field("type") != "text" {
				continue
			}
			annotations, _ := part.Array("annotations")
			for _, a := range annotations.All() {
				citation, err := common.ReadableObject(a, "output_text_range")
				if err != nil {
					return nil, err
				}
				span, ok := ir.CitationTextRange(citation)
				if !ok {
					continue
				}
				chunk := jsonx.Int(int64(chunks.Len()))
				chunks.Append(groundingChunk(citation))
				for _, seg := range c.segments[ir.PartPath(c.index, i, j).Join("text").Key()] {
					start, end := max(seg.start, span.Start), min(seg.end, span.EndExclusive)
					if end <= start {
						continue
					}
					text, _ := parts.At(seg.part).(*jsonx.Object).String("text")
					if indexes[seg.part] == nil {
						indexes[seg.part] = shared.UTF16ToUTF8(text)
					}
					offset := seg.offset - seg.start
					from, to, err := indexes[seg.part].UTF16RangeToUTF8(ir.TextRange{Start: start + offset, EndExclusive: end + offset})
					if err != nil {
						return nil, err
					}
					segment := jsonx.NewObject(
						jsonx.M("partIndex", jsonx.Int(int64(seg.part))),
						jsonx.M("startIndex", jsonx.Int(int64(from))),
						jsonx.M("endIndex", jsonx.Int(int64(to))),
						jsonx.M("text", text[from:to]),
					)
					supports.Append(jsonx.NewObject(jsonx.M("groundingChunkIndices", jsonx.NewArray(chunk)), jsonx.M("segment", segment)))
				}
			}
		}
	}
	if chunks.Len() == 0 {
		return nil, nil
	}
	return jsonx.NewObject(jsonx.M("groundingChunks", chunks), jsonx.M("groundingSupports", supports)), nil
}
