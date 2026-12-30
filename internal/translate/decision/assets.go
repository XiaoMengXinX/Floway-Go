package decision

import (
	"fmt"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

type assetIndex struct {
	byRef map[string]Part
	keys  []string
}

func buildAssetIndex(assets *jsonx.Object) assetIndex {
	idx := assetIndex{byRef: make(map[string]Part)}
	for key, v := range assets.All() {
		a, ok := v.(*jsonx.Object)
		if kind := a.Field("type"); key == "" || !ok || kind != jsonx.Undefined && kind != "image" {
			continue
		}
		format, ok := a.String("format")
		if !ok {
			format = "png"
		} else if format == "jpg" {
			format = "jpeg"
		}
		data, ok := a.Text("data_base64")
		if !ok {
			data = ""
		}
		idx.byRef[key] = Part{Type: "image", Source: inline(data, "image/"+format)}
		idx.keys = append(idx.keys, key)
	}
	slices.SortStableFunc(idx.keys, func(a, b string) int { return jsonx.UTF16Len(b) - jsonx.UTF16Len(a) })
	return idx
}

func (idx assetIndex) scan(text string, ref func(string), literal func(string)) bool {
	if len(idx.keys) == 0 {
		return false
	}
	if _, ok := idx.byRef[text]; ok {
		ref(text)
		return true
	}
	end := jsonx.UTF16Len(text)
	cursor := 0
	for cursor < end {
		pos := end
		var match string
		for _, key := range idx.keys {
			if i := jsonx.IndexOf(text, key, cursor); i >= 0 && i < pos {
				pos, match = i, key
				if i == cursor {
					break
				}
			}
		}
		if pos == end {
			break
		}
		if literal != nil && cursor < pos {
			literal(jsonx.Slice(text, cursor, pos))
		}
		ref(match)
		cursor = pos + jsonx.UTF16Len(match)
	}
	if cursor != 0 && cursor < end && literal != nil {
		literal(jsonx.Slice(text, cursor, end))
	}
	return cursor != 0
}

func (idx assetIndex) split(text string) []Part {
	var parts []Part
	idx.scan(text, func(key string) {
		parts = append(parts, idx.byRef[key])
	}, func(s string) {
		parts = append(parts, Part{Type: "text", Text: s})
	})
	return parts
}

func (idx assetIndex) walk(value jsonx.Value, visit func(string)) {
	if len(idx.keys) == 0 {
		return
	}
	switch v := value.(type) {
	case string:
		idx.scan(v, visit, nil)
	case *jsonx.Array:
		for _, x := range v.All() {
			idx.walk(x, visit)
		}
	case *jsonx.Object:
		for _, x := range v.All() {
			idx.walk(x, visit)
		}
	}
}

func (idx assetIndex) collect(value jsonx.Value) []Part {
	seen := map[string]bool{}
	var images []Part
	idx.walk(value, func(key string) {
		if !seen[key] {
			seen[key] = true
			images = append(images, idx.byRef[key])
		}
	})
	return images
}

func (idx assetIndex) questionReferences(q Question) []AssetReference {
	var refs []AssetReference
	seen := map[string]bool{}
	visit := func(key string) {
		if !seen[key] {
			seen[key] = true
			refs = append(refs, AssetReference{q.Name, key})
		}
	}
	if c := q.Instructions; c != nil && c.Kind == "json" {
		idx.walk(c.Value, visit)
	}
	idx.walk(q.Criteria.Field("true"), visit)
	idx.walk(q.Criteria.Field("false"), visit)
	for _, o := range q.Options {
		idx.walk(o.Description, visit)
	}
	for _, l := range q.Levels {
		idx.walk(l.Label, visit)
		idx.walk(l.Description, visit)
	}
	return refs
}

func systemOneImageFormat(mime string) string {
	switch {
	case strings.EqualFold(mime, "image/jpeg"), strings.EqualFold(mime, "image/jpg"):
		return "jpeg"
	case strings.EqualFold(mime, "image/png"):
		return "png"
	}
	return ""
}

func systemOneAsset(part Part, i int) (format string, data jsonx.Value, reason string) {
	if part.Type != "image" {
		return "", "", part.Type + " evidence cannot reach a System One target"
	}
	data, ok := part.Source.Text("data")
	if !ok {
		return "", "", fmt.Sprintf("image %d must be a base64 data URL to reach a System One target", i)
	}
	mime, _ := part.Source.String("mimeType")
	format = systemOneImageFormat(mime)
	if format == "" {
		return "", "", fmt.Sprintf("image %d must be png or jpg to reach a System One target", i)
	}
	return format, data, ""
}

func stripImageWhitespace(value jsonx.Value) jsonx.Value {
	data, ok := value.(string)
	if !ok {
		return value
	}
	// Copy the original bytes between whitespace characters, including WTF-8.
	var clean common.TextAccumulator
	start := 0
	for at, r := range data {
		if jsonx.IsSpace(r) {
			clean.Append(data[start:at])
			start = at + len(string(r))
		}
	}
	if start == 0 {
		return data
	}
	clean.Append(data[start:])
	return clean.String()
}
