package openairesponses

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

var FormatItemID = formatItemID

const (
	TagArray  = tagArray
	TagObject = tagObject
	TagEnd    = tagEnd
)

func WriteTag(stream HashStream, tag byte) error {
	f := framer{stream: stream}
	f.tag(tag)
	return f.flush()
}

// WriteObject writes an object without the members in omit, and with every value
// replaced by its key if keyAsValue is set.
func WriteObject(stream HashStream, object *jsonx.Object, omit []string, keyAsValue bool) error {
	f := framer{stream: stream}
	keep := func(key string, _ jsonx.Value) bool {
		for _, omitted := range omit {
			if key == omitted {
				return false
			}
		}
		return true
	}
	writeValue := func(_ string, value jsonx.Value) { f.value(value) }
	if keyAsValue {
		writeValue = func(key string, _ jsonx.Value) { f.value(key) }
	}
	f.object(object, keep, writeValue)
	return f.flush()
}

func (s *HistoryState) Sealed() HashCheckpoint { return s.sealed }
func (s *HistoryState) IsPending() bool        { return s.pending != nil }
