package roundtrip

import (
	"errors"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Provenance remembers the appends to a text that is not emitted yet. The zero
// value is ready to use.
type Provenance struct {
	spans []ProvenanceSpan
	bytes int // length of the text after the last append
}

// ProvenanceSpan is a range of a text in UTF-16 code units and the fragments of
// which it consists, if they are known.
type ProvenanceSpan struct {
	Start, EndExclusive int
	FragmentIDs         []int
}

// Append records that a text, which only ever grows, now ends in the given
// addition, and returns the range of the latter.
func (p *Provenance) Append(fullText, addition string, fragmentIDs []int) (ProvenanceSpan, error) {
	span := ProvenanceSpan{FragmentIDs: fragmentIDs}
	if n := len(p.spans); n > 0 && len(fullText) == p.bytes+len(addition) && strings.HasSuffix(fullText, addition) {
		// Counting from the last append avoids walking the text every time.
		span.Start = p.spans[n-1].EndExclusive
		span.EndExclusive = span.Start + jsonx.UTF16Len(addition)
	} else {
		span.EndExclusive = jsonx.UTF16Len(fullText)
		span.Start = max(span.EndExclusive-jsonx.UTF16Len(addition), 0)
		if jsonx.Slice(fullText, span.Start, span.EndExclusive) != addition {
			return ProvenanceSpan{}, errors.New("Provenance append does not match accumulated text")
		}
	}
	p.bytes = len(fullText)
	p.spans = append(p.spans, span)
	return span, nil
}

// Replay emits text, which is that of the last append or longer, in the pieces
// in which it was appended.
func (p *Provenance) Replay(text string, emit func(text string, fragmentIDs []int) error) error {
	return replaySpans(text, p.spans, emit)
}

// replaySpans emits every span with its fragments and what is between them
// without.
func replaySpans(finalText string, spans []ProvenanceSpan, emit func(text string, fragmentIDs []int) error) error {
	text := newUTF16Text(finalText)
	position := 0
	emitGap := func(end int) error {
		if position == end {
			return nil
		}
		return emit(text.slice(position, end), nil)
	}
	for _, span := range spans {
		if span.Start < position || span.EndExclusive < span.Start || span.EndExclusive > text.length {
			return jsonx.RangeErrorf("Text provenance spans must be ordered, disjoint, and in bounds")
		}
		if err := emitGap(span.Start); err != nil {
			return err
		}
		if err := emit(text.slice(span.Start, span.EndExclusive), span.FragmentIDs); err != nil {
			return err
		}
		position = span.EndExclusive
	}
	return emitGap(text.length)
}
