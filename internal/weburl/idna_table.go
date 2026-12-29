package weburl

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"io"
	"slices"
	"sort"
	"sync"
)

//go:embed idna.gz
var idnaData []byte

// properties packs what the validity criteria need to know of a code point.
// gen/main.go describes the layout.
type properties uint32

type status uint8

const (
	disallowed status = iota
	valid
	ignored
	mapped
)

type bidiClass uint8

const (
	bidiOther bidiClass = iota
	bidiL
	bidiR
	bidiAL
	bidiAN
	bidiEN
	bidiES
	bidiCS
	bidiET
	bidiON
	bidiBN
	bidiNSM
)

type joiningType uint8

const (
	joiningNone joiningType = iota
	joiningLeft
	joiningRight
	joiningDual
	joiningTransparent
)

func (p properties) status() status       { return status(p & 3) }
func (p properties) bidi() bidiClass      { return bidiClass(p >> 2 & 15) }
func (p properties) joining() joiningType { return joiningType(p >> 6 & 7) }
func (p properties) isMark() bool         { return p>>9&1 != 0 }
func (p properties) class() uint8         { return uint8(p >> 10) }

const virama = 9 // canonical combining class

// idnaTable is the Unicode data of internationalized domain names.
type idnaTable struct {
	starts     []rune // of the runs of code points with equal properties
	runs       []properties
	mappings   map[rune][]rune
	decomposed map[rune][]rune // canonical, one step
	composed   map[[2]rune]rune
}

var loadIDNATable = sync.OnceValue(func() *idnaTable {
	r, err := gzip.NewReader(bytes.NewReader(idnaData))
	if err != nil {
		panic("weburl: embedded Unicode data: " + err.Error())
	}
	data, err := io.ReadAll(r)
	if err != nil {
		panic("weburl: embedded Unicode data: " + err.Error())
	}
	next := func() rune {
		value, n := binary.Uvarint(data)
		data = data[n:]
		return rune(value)
	}
	readMappings := func() map[rune][]rune {
		count := next()
		mappings := make(map[rune][]rune, count)
		from := rune(0)
		for range count {
			from += next()
			to := make([]rune, next())
			for i := range to {
				to[i] = next()
			}
			mappings[from] = to
		}
		return mappings
	}

	t := &idnaTable{composed: map[[2]rune]rune{}}
	for start := rune(0); start < 0x110000; {
		t.starts = append(t.starts, start)
		start += next()
		t.runs = append(t.runs, properties(next()))
	}
	t.mappings, t.decomposed = readMappings(), readMappings()
	excluded := map[rune]bool{}
	for range next() {
		excluded[next()] = true
	}
	for r, parts := range t.decomposed {
		if !excluded[r] {
			t.composed[[2]rune{parts[0], parts[1]}] = r
		}
	}
	return t
})

func (t *idnaTable) lookup(r rune) properties {
	return t.runs[sort.Search(len(t.starts), func(i int) bool { return t.starts[i] > r })-1]
}

// Hangul syllables are composed of a leading consonant, a vowel and an optional
// trailing consonant by arithmetic.
const (
	hangulBase, hangulCount = 0xAC00, leadCount * vowelCount * trailCount
	leadBase, leadCount     = 0x1100, 19
	vowelBase, vowelCount   = 0x1161, 21
	trailBase, trailCount   = 0x11A7, 28 // the first stands for none
)

// normalize converts text to Normalization Form C.
func (t *idnaTable) normalize(text []rune) []rune {
	decomposed := make([]rune, 0, len(text))
	for _, r := range text {
		decomposed = t.appendDecomposed(decomposed, r)
	}
	for i := 0; i < len(decomposed); i++ {
		start := i
		for i < len(decomposed) && t.lookup(decomposed[i]).class() != 0 {
			i++
		}
		slices.SortStableFunc(decomposed[start:i], func(a, b rune) int {
			return int(t.lookup(a).class()) - int(t.lookup(b).class())
		})
	}
	return t.compose(decomposed)
}

func (t *idnaTable) appendDecomposed(out []rune, r rune) []rune {
	if s := r - hangulBase; s >= 0 && s < hangulCount {
		out = append(out, leadBase+s/(vowelCount*trailCount), vowelBase+s/trailCount%vowelCount)
		if trail := s % trailCount; trail != 0 {
			out = append(out, trailBase+trail)
		}
		return out
	}
	parts, ok := t.decomposed[r]
	if !ok {
		return append(out, r)
	}
	for _, part := range parts {
		out = t.appendDecomposed(out, part)
	}
	return out
}

// compose joins every character with the last starter before it if no character
// in between blocks it. It reuses text.
func (t *idnaTable) compose(text []rune) []rune {
	out := text[:0]
	starter := -1
	previous := uint8(0) // class of the last character of out
	for _, r := range text {
		class := t.lookup(r).class()
		if starter >= 0 && (len(out)-1 == starter || previous != 0 && previous < class) {
			if joined, ok := t.composePair(out[starter], r); ok {
				out[starter] = joined
				continue
			}
		}
		if class == 0 {
			starter = len(out)
		}
		previous = class
		out = append(out, r)
	}
	return out
}

func (t *idnaTable) composePair(a, b rune) (rune, bool) {
	if lead, vowel := a-leadBase, b-vowelBase; lead >= 0 && lead < leadCount && vowel >= 0 && vowel < vowelCount {
		return hangulBase + (lead*vowelCount+vowel)*trailCount, true
	}
	if s, trail := a-hangulBase, b-trailBase; s >= 0 && s < hangulCount && s%trailCount == 0 && trail > 0 && trail < trailCount {
		return a + trail, true
	}
	joined, ok := t.composed[[2]rune{a, b}]
	return joined, ok
}
