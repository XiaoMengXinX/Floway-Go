package collation

import (
	"bytes"
	"cmp"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"io"
	"slices"
	"sync"

	"golang.org/x/text/unicode/norm"
)

//go:embed root.gz
var rootData []byte

type element struct {
	primary             uint32
	secondary, tertiary uint16
}

const (
	commonSecondary = 0x20
	commonTertiary  = 0x02
)

// Primary weights of the table are doubled to leave room for numberPrimary. The
// characters it does not list follow in groups.
const (
	zeroPrimary       = 2 * 0x2278 // of the digit 0
	numberPrimary     = zeroPrimary - 1
	siniformPrimary   = 1 << 18
	hanPrimary        = 1 << 21
	unassignedPrimary = 1 << 23 // in code point order
	specialPrimary    = 1 << 24 // U+FFFD and U+FFFF
)

type table struct {
	single map[rune][]element
	// contractions holds the mappings of sequences, and prefixes every
	// sequence that a longer one starts with.
	contractions map[string][]element
	prefixes     map[string]bool
	zeros        []rune         // ascending
	classes      map[rune]uint8 // non-zero canonical combining classes
}

var root = sync.OnceValue(func() *table {
	r, err := gzip.NewReader(bytes.NewReader(rootData))
	if err != nil {
		panic("collation: embedded table: " + err.Error())
	}
	data, err := io.ReadAll(r)
	if err != nil {
		panic("collation: embedded table: " + err.Error())
	}
	next := func() uint32 {
		value, n := binary.Uvarint(data)
		data = data[n:]
		return uint32(value)
	}

	t := &table{single: map[rune][]element{}, contractions: map[string][]element{}, prefixes: map[string]bool{}, classes: map[rune]uint8{}}
	var mappings [][]element
	for range next() {
		text := make([]rune, next())
		for i := range text {
			text[i] = rune(next())
		}
		elements := make([]element, next())
		for i := range elements {
			elements[i] = element{next(), uint16(next()), uint16(next())}
		}
		mappings = append(mappings, elements)
		if len(text) == 1 {
			t.single[text[0]] = elements
			continue
		}
		t.contractions[string(text)] = elements
		for i := 1; i < len(text); i++ {
			t.prefixes[string(text[:i])] = true
		}
	}
	for _, primary := range []uint32{siniformPrimary, hanPrimary} {
		for range next() {
			first, last := rune(next()), rune(next())
			for r := first; r <= last; r++ {
				t.single[r] = []element{{primary, commonSecondary, commonTertiary}}
				primary++
			}
		}
	}
	// The file gives Han characters inside compatibility characters such as ㊥
	// two code point based weights, which are replaced by those just assigned.
	for _, mapped := range mappings {
		for i := range mapped {
			e := &mapped[i]
			switch {
			case e.primary >= 0xFFFD:
				e.primary = specialPrimary + e.primary
			case e.primary >= 0xFB40 && i+1 < len(mapped):
				r := rune((e.primary-0xFB40)%0x40<<15 | mapped[i+1].primary&0x7FFF)
				e.primary = t.single[r][0].primary
				mapped[i+1].primary = 0
			default:
				e.primary *= 2
			}
		}
	}
	for range next() {
		t.zeros = append(t.zeros, rune(next()))
	}
	slices.Sort(t.zeros)
	for range next() {
		t.classes[rune(next())] = uint8(next())
	}
	return t
})

func (t *table) digit(r rune) (uint32, bool) {
	i, found := slices.BinarySearch(t.zeros, r)
	if !found {
		i--
	}
	if i < 0 || r > t.zeros[i]+9 {
		return 0, false
	}
	return uint32(r - t.zeros[i]), true
}

// match returns the elements of the longest mapped start of text and the number
// of code points it covers. Combining marks that belong to it but follow others
// are moved to the front of text.
func (t *table) match(text []rune) ([]element, int) {
	elements, ok := t.single[text[0]]
	if !ok {
		elements = []element{{unassignedPrimary + uint32(text[0]), commonSecondary, commonTertiary}}
	}
	n := 1
	if !t.prefixes[string(text[:1])] {
		return elements, n
	}
	for end := 2; end <= len(text) && t.prefixes[string(text[:end-1])]; end++ {
		if longer, ok := t.contractions[string(text[:end])]; ok {
			elements, n = longer, end
		}
	}
	matched := string(text[:n])
	blocked := uint8(0)
	for i := n; i < len(text); i++ {
		class := t.classes[text[i]]
		if class == 0 {
			break
		}
		if class > blocked {
			if longer, ok := t.contractions[matched+string(text[i])]; ok {
				mark := text[i]
				copy(text[n+1:i+1], text[n:i])
				text[n] = mark
				matched += string(mark)
				elements = longer
				n++
				continue
			}
		}
		blocked = class
	}
	return elements, n
}

// normalize returns the canonical decomposition of s.
func (t *table) normalize(s string) []rune {
	text := decode(norm.NFD.String(s))
	for i := 0; i < len(text); i++ {
		start := i
		for i < len(text) && t.classes[text[i]] != 0 {
			i++
		}
		slices.SortStableFunc(text[start:i], func(a, b rune) int { return cmp.Compare(t.classes[a], t.classes[b]) })
	}
	return text
}
