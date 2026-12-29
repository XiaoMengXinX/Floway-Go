package shared

import (
	"math"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
)

// coordinate is a way to count positions in a text.
type coordinate int

const (
	codePoints coordinate = iota
	utf16Units
	utf8Bytes
	coordinates // their number
)

// extent is a length in every coordinate.
type extent [coordinates]int

var (
	pairExtent          = extent{codePoints: 1, utf16Units: 2, utf8Bytes: 4}
	loneSurrogateExtent = extent{codePoints: 1, utf16Units: 1, utf8Bytes: 3}
)

// insideCharacter marks a position that is not between two characters.
const insideCharacter = math.MaxUint32

// TextCoordinateIndex converts ranges of a growing text between UTF-16 code
// units and another coordinate. An index serves the one direction for which it
// was created. A lone surrogate counts as a character of three UTF-8 bytes.
type TextCoordinateIndex struct {
	from, to coordinate
	// boundaries[i] is the position in the target coordinate that corresponds to
	// position i.
	boundaries     []uint32
	length         extent
	loneSurrogates int
	endsInHigh     bool // the last character is a lone high surrogate
}

func newTextCoordinateIndex(from, to coordinate, text string) *TextCoordinateIndex {
	x := &TextCoordinateIndex{from: from, to: to, boundaries: []uint32{0}}
	x.Append(text)
	return x
}

// CodePointsToUTF16 returns an index for [TextCoordinateIndex.CodePointRangeToUTF16].
func CodePointsToUTF16(text string) *TextCoordinateIndex {
	return newTextCoordinateIndex(codePoints, utf16Units, text)
}

// UTF16ToCodePoints returns an index for [TextCoordinateIndex.UTF16RangeToCodePoints].
func UTF16ToCodePoints(text string) *TextCoordinateIndex {
	return newTextCoordinateIndex(utf16Units, codePoints, text)
}

// UTF16ToUTF8 returns an index for [TextCoordinateIndex.UTF16RangeToUTF8].
func UTF16ToUTF8(text string) *TextCoordinateIndex {
	return newTextCoordinateIndex(utf16Units, utf8Bytes, text)
}

// UTF8ToUTF16 returns an index for [TextCoordinateIndex.UTF8RangeToUTF16].
func UTF8ToUTF16(text string) *TextCoordinateIndex {
	return newTextCoordinateIndex(utf8Bytes, utf16Units, text)
}

// Append extends the text, at a cost proportional to the addition. A surrogate
// pair may be split between two calls.
func (x *TextCoordinateIndex) Append(text string) {
	x.boundaries = slices.Grow(x.boundaries, len(text))
	for _, unit := range jsonx.UTF16Units(text) {
		isHigh, isLow := unit&0xFC00 == 0xD800, unit&0xFC00 == 0xDC00
		switch {
		case isLow && x.endsInHigh:
			x.dropLast(loneSurrogateExtent)
			x.loneSurrogates--
			x.add(pairExtent)
		case isHigh || isLow:
			x.loneSurrogates++
			x.add(loneSurrogateExtent)
		default:
			size := extent{codePoints: 1, utf16Units: 1, utf8Bytes: 1}
			if unit >= 0x80 {
				size[utf8Bytes]++
			}
			if unit >= 0x800 {
				size[utf8Bytes]++
			}
			x.add(size)
		}
		x.endsInHigh = isHigh
	}
}

func (x *TextCoordinateIndex) add(character extent) {
	for range character[x.from] - 1 {
		x.boundaries = append(x.boundaries, insideCharacter)
	}
	for i := range x.length {
		x.length[i] += character[i]
	}
	x.boundaries = append(x.boundaries, uint32(x.length[x.to]))
}

func (x *TextCoordinateIndex) dropLast(character extent) {
	for i := range x.length {
		x.length[i] -= character[i]
	}
	x.boundaries = x.boundaries[:len(x.boundaries)-character[x.from]]
}

// CheckUTF16Length returns an error unless the text has the given length.
func (x *TextCoordinateIndex) CheckUTF16Length(length int) error {
	if x.length[utf16Units] != length {
		return jsonx.TypeErrorf("Text coordinate index covers %d UTF-16 units, not %d", x.length[utf16Units], length)
	}
	return nil
}

func (x *TextCoordinateIndex) requireCodePoints() error {
	if x.from != codePoints {
		return jsonx.TypeErrorf("Text coordinate index does not map code points to UTF-16")
	}
	return nil
}

func (x *TextCoordinateIndex) requireUTF8() error {
	if x.from != utf8Bytes {
		return jsonx.TypeErrorf("Text coordinate index does not map UTF-8 to UTF-16")
	}
	return nil
}

func (x *TextCoordinateIndex) requireWellFormed() error {
	if x.loneSurrogates > 0 {
		return jsonx.TypeErrorf("UTF-8 byte coordinates require well-formed Unicode")
	}
	return nil
}

// CodePointLength returns the length of the text in code points.
func (x *TextCoordinateIndex) CodePointLength() (int, error) {
	return x.length[codePoints], x.requireCodePoints()
}

// UTF8Length returns the length of the text in UTF-8 bytes.
func (x *TextCoordinateIndex) UTF8Length() (int, error) {
	return x.length[utf8Bytes], x.requireUTF8()
}

// CodePointRangeToUTF16 converts a half-open range of code points.
func (x *TextCoordinateIndex) CodePointRangeToUTF16(start, end int) (ir.TextRange, error) {
	if err := x.requireCodePoints(); err != nil {
		return ir.TextRange{}, err
	}
	if start < 0 || end < start {
		return ir.TextRange{}, jsonx.RangeErrorf("Invalid code-point range")
	}
	if end > x.length[codePoints] {
		return ir.TextRange{}, jsonx.RangeErrorf("Code-point range exceeds text")
	}
	return ir.TextRange{Start: int(x.boundaries[start]), EndExclusive: int(x.boundaries[end])}, nil
}

// UTF8RangeToUTF16 converts a half-open range of UTF-8 bytes.
func (x *TextCoordinateIndex) UTF8RangeToUTF16(start, end int) (ir.TextRange, error) {
	if err := x.requireUTF8(); err != nil {
		return ir.TextRange{}, err
	}
	if err := x.requireWellFormed(); err != nil {
		return ir.TextRange{}, err
	}
	if start < 0 || end < start {
		return ir.TextRange{}, jsonx.RangeErrorf("Invalid UTF-8 byte range")
	}
	if end > x.length[utf8Bytes] {
		return ir.TextRange{}, jsonx.RangeErrorf("UTF-8 byte range exceeds text")
	}
	from, to := x.boundaries[start], x.boundaries[end]
	if from == insideCharacter || to == insideCharacter {
		return ir.TextRange{}, jsonx.RangeErrorf("UTF-8 byte range splits a character")
	}
	return ir.TextRange{Start: int(from), EndExclusive: int(to)}, nil
}

// UTF16RangeToCodePoints converts a range to code points.
func (x *TextCoordinateIndex) UTF16RangeToCodePoints(r ir.TextRange) (start, end int, err error) {
	if x.from != utf16Units || x.to != codePoints {
		return 0, 0, jsonx.TypeErrorf("Text coordinate index does not map UTF-16 to code points")
	}
	return x.convertUTF16(r)
}

// UTF16RangeToUTF8 converts a range to UTF-8 bytes.
func (x *TextCoordinateIndex) UTF16RangeToUTF8(r ir.TextRange) (start, end int, err error) {
	if x.from != utf16Units || x.to != utf8Bytes {
		return 0, 0, jsonx.TypeErrorf("Text coordinate index does not map UTF-16 to UTF-8")
	}
	if err := x.requireWellFormed(); err != nil {
		return 0, 0, err
	}
	return x.convertUTF16(r)
}

func (x *TextCoordinateIndex) convertUTF16(r ir.TextRange) (start, end int, err error) {
	if r.Start >= 0 && r.Start <= r.EndExclusive && r.EndExclusive <= x.length[utf16Units] {
		from, to := x.boundaries[r.Start], x.boundaries[r.EndExclusive]
		if from != insideCharacter && to != insideCharacter {
			return int(from), int(to), nil
		}
	}
	return 0, 0, jsonx.RangeErrorf("output IR range is outside text or splits a surrogate pair")
}
