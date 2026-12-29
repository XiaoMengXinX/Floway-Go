package roundtrip

import (
	"sort"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// utf16Text is a text of which many ranges in UTF-16 code units are needed.
type utf16Text struct {
	text   string
	length int
	// marks are positions between characters at regular distances. There are none
	// if every character is one byte, so that both coordinates agree.
	marks []textMark
}

type textMark struct{ units, bytes int }

const markDistance = 256

func newUTF16Text(text string) *utf16Text {
	t := &utf16Text{text: text, length: jsonx.UTF16Len(text)}
	if t.length == len(text) {
		return t
	}
	for position, rest := (textMark{}), text; rest != ""; {
		t.marks = append(t.marks, position)
		var head string
		head, rest = jsonx.CutUTF16(rest, markDistance)
		position.units += jsonx.UTF16Len(head)
		position.bytes += len(head)
	}
	return t
}

// slice is jsonx.Slice for non-negative positions, at a cost proportional to
// the length of the result.
func (t *utf16Text) slice(start, end int) string {
	if t.marks == nil {
		end = min(end, t.length)
		if start >= end {
			return ""
		}
		return t.text[start:end]
	}
	next := sort.Search(len(t.marks), func(i int) bool { return t.marks[i].units > start })
	mark := t.marks[next-1]
	return jsonx.Slice(t.text[mark.bytes:], start-mark.units, end-mark.units)
}
