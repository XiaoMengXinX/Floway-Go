package geminigeneratecontent

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"strings"
)

type chunkEntry struct {
	position int
	item     object
}
type chunkKey struct{ kind, uri string }

func appendChunk(chunks *j.Array, index map[chunkKey]chunkEntry, chunk any) {
	for _, kind := range []string{"web", "image"} {
		keys := []string{"uri", "title", "domain"}
		if kind == "image" {
			keys = []string{"imageUri", "sourceUri", "domain", "title"}
		}
		item := field(as(chunk), kind)
		key := keys[0]
		uri := str(item, key)
		if uri == "" {
			continue
		}
		id := chunkKey{kind, uri}
		if entry, found := index[id]; found {
			old := entry.item
			merged := j.NewObject()
			changed := false
			for _, k := range keys {
				value := old.Field(k)
				if value == j.Undefined || value == nil {
					value = item.Field(k)
					changed = changed || value != old.Field(k)
				}
				if k == key {
					value = uri
				}
				merged.Set(k, value)
			}
			if changed {
				index[id] = chunkEntry{entry.position, merged}
				chunks.Set(entry.position, j.NewObject(j.M(kind, merged)))
			}
			return
		}
		index[id] = chunkEntry{chunks.Len(), item}
		break
	}
	chunks.Append(chunk)
}
func mergeGrounding(existing, incoming object) object {
	out := existing
	for _, k := range []string{"webSearchQueries", "imageSearchQueries", "groundingChunks"} {
		extra := arr(incoming, k)
		if extra.Len() == 0 {
			continue
		}
		if out == existing {
			out = existing.ShallowCopy()
		}
		items := j.NewArray(arr(existing, k).Items()...)
		if k == "groundingChunks" {
			index := make(map[chunkKey]chunkEntry, items.Len())
			for i, v := range items.All() {
				for _, id := range []chunkKey{{"web", str(field(as(v), "web"), "uri")}, {"image", str(field(as(v), "image"), "imageUri")}} {
					if _, found := index[id]; id.uri != "" && !found {
						index[id] = chunkEntry{i, field(as(v), id.kind)}
					}
				}
			}
			for _, v := range extra.All() {
				appendChunk(items, index, v)
			}
		} else {
			items.Append(extra.Items()...)
		}
		out.Set(k, items)
	}
	return out
}
func (h *helper) commit(result execution) {
	h.grounding = mergeGrounding(h.grounding, result.grounding)
	if result.metadata.Len() > 0 {
		if h.metadata == nil {
			h.metadata = j.NewArray()
		}
		h.metadata.Append(result.metadata.Items()...)
	}
}
func (h *helper) apply(candidate object) {
	old := field(candidate, "groundingMetadata")
	if merged := mergeGrounding(old, h.grounding); merged != old {
		candidate.Set("groundingMetadata", merged)
	}
	if h.metadata.Len() > 0 {
		a := j.NewArray(arr(field(candidate, "urlContextMetadata"), "urlMetadata").Items()...)
		a.Append(h.metadata.Items()...)
		candidate.Set("urlContextMetadata", j.NewObject(j.M("urlMetadata", a)))
	}
}
func buildResult(kind string, args, response, visible object, parts *j.Array) object {
	replay := j.NewObject(j.M("toolCallArgs", args), j.M("response", response))
	result := j.NewObject(j.M("response", response))
	if parts.Len() > 0 {
		replay.Set("responseParts", parts)
		result.Set("responseParts", parts)
	}
	result.Set("toolType", kind)
	result.Set("toolCallArgs", args)
	result.Set("toolResponse", visible)
	result.Set("replayData", replay)
	return result
}
func formatSearchResults(groups *j.Array) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, v := range groups.All() {
		if i > 0 {
			b.WriteString(", ")
		}
		group := as(v)
		b.WriteString("SearchResults(")
		if has(group, "query") {
			b.WriteString("query=" + quoted(group.Field("query")) + ", ")
		}
		b.WriteString("results=[")
		for k, row := range arr(group, "results").All() {
			if k > 0 {
				b.WriteString(", ")
			}
			result := as(row)
			b.WriteString("PerQueryResult(index=" + quoted(result.Field("index")))
			if has(result, "publicationTime") {
				b.WriteString(", publication_time=" + quoted(result.Field("publicationTime")))
			}
			b.WriteString(", snippet=" + quoted(result.Field("snippet")) + ", source_title=" + quoted(result.Field("sourceTitle")) + ", url=" + quoted(result.Field("url")) + ")")
		}
		b.WriteString("])")
	}
	b.WriteByte(']')
	return b.String()
}
func quoted(v any) string {
	b, err := j.Encode(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}
func resultRow(index, snippet, title, url string) object {
	return j.NewObject(j.M("index", index), j.M("snippet", snippet), j.M("sourceTitle", title), j.M("url", url))
}
func webChunk(uri, title string) object {
	item := j.NewObject(j.M("uri", uri))
	if title != "" {
		item.Set("title", title)
	}
	if domain, ok := websearch.ExtractURLHostname(uri); ok {
		item.Set("domain", domain)
	}
	return j.NewObject(j.M("web", item))
}
