package jsregexp

import (
	"bytes"
	"cmp"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"slices"
	"sort"
	"sync"
	"unicode"
)

//go:embed unicode_sets.json.gz
var unicodeDataGzip []byte

type codePointRange struct{ from, to rune }

// codePointSet is a sorted list of disjoint, non-adjacent ranges.
type codePointSet []codePointRange

// newCodePointSet sorts and merges ranges in place.
func newCodePointSet(ranges []codePointRange) codePointSet {
	slices.SortFunc(ranges, func(a, b codePointRange) int { return cmp.Compare(a.from, b.from) })
	out := ranges[:0]
	for _, r := range ranges {
		if n := len(out); n > 0 && r.from <= out[n-1].to+1 {
			out[n-1].to = max(out[n-1].to, r.to)
			continue
		}
		out = append(out, r)
	}
	return out
}

func (s codePointSet) contains(c rune) bool {
	i := sort.Search(len(s), func(i int) bool { return s[i].to >= c })
	return i < len(s) && s[i].from <= c
}

func (s codePointSet) complement() codePointSet {
	out := make(codePointSet, 0, len(s)+1)
	next := rune(0)
	for _, r := range s {
		if r.from > next {
			out = append(out, codePointRange{next, r.from - 1})
		}
		next = r.to + 1
	}
	if next <= unicode.MaxRune {
		out = append(out, codePointRange{next, unicode.MaxRune})
	}
	return out
}

func (s codePointSet) intersect(other codePointSet) codePointSet {
	var out codePointSet
	for len(s) > 0 && len(other) > 0 {
		from, to := max(s[0].from, other[0].from), min(s[0].to, other[0].to)
		if from <= to {
			out = append(out, codePointRange{from, to})
		}
		if s[0].to < other[0].to {
			s = s[1:]
		} else {
			other = other[1:]
		}
	}
	return out
}

func (s codePointSet) subtract(other codePointSet) codePointSet {
	return s.intersect(other.complement())
}

var (
	digits          = codePointSet{{'0', '9'}}
	wordCharacters  = codePointSet{{'0', '9'}, {'A', 'Z'}, {'_', '_'}, {'a', 'z'}}
	whiteSpace      = codePointSet{{'\t', '\r'}, {' ', ' '}, {0xA0, 0xA0}, {0x1680, 0x1680}, {0x2000, 0x200A}, {0x2028, 0x2029}, {0x202F, 0x202F}, {0x205F, 0x205F}, {0x3000, 0x3000}, {0xFEFF, 0xFEFF}}
	lineTerminators = codePointSet{{'\n', '\n'}, {'\r', '\r'}, {0x2028, 0x2029}}

	// wordCharactersIgnoreCase is wordCharacters with the equivalents that
	// flag i adds in Unicode mode.
	wordCharactersIgnoreCase = codePointSet{{'0', '9'}, {'A', 'Z'}, {'_', '_'}, {'a', 'z'}, {longS, longS}, {kelvinSign, kelvinSign}}
)

const (
	longS      = 0x17F
	kelvinSign = 0x212A
)

// unicodeData is Node's Unicode data: Go's tables follow another version.
type unicodeData struct {
	generalCategory, script, scriptExtensions, binary map[string]codePointSet
	strings                                           map[string]stringProperty

	// equivalents maps each character that has case-insensitive equivalents in
	// Unicode mode to all of them, itself included, and fold to the one V8
	// represents them by. cased lists the keys of equivalents.
	equivalents map[rune][]rune
	fold        map[rune]rune
	cased       []rune
	// unfoldedUnits have equivalents in Unicode mode only.
	unfoldedUnits map[rune]bool
}

// stringProperty is a property that contains strings of several characters.
type stringProperty struct {
	set     codePointSet
	strings []string
}

var loadUnicodeData = sync.OnceValue(func() *unicodeData {
	var file struct {
		GeneralCategory, Script, ScriptExtensions, Binary map[string]int
		Strings                                           map[string]struct {
			Set     int
			Strings []string
		}
		Fold, UnfoldedUnits []rune
		Sets                [][]rune
	}
	r, err := gzip.NewReader(bytes.NewReader(unicodeDataGzip))
	if err == nil {
		err = json.NewDecoder(r).Decode(&file)
	}
	if err != nil {
		panic("jsregexp: embedded Unicode data: " + err.Error())
	}
	sets := make([]codePointSet, len(file.Sets))
	for i, deltas := range file.Sets {
		set, previous := make([]codePointRange, len(deltas)/2), rune(0)
		for j := range set {
			set[j].from = previous + deltas[2*j]
			set[j].to = set[j].from + deltas[2*j+1]
			previous = set[j].to
		}
		sets[i] = newCodePointSet(set)
	}
	resolve := func(names map[string]int) map[string]codePointSet {
		out := make(map[string]codePointSet, len(names))
		for name, i := range names {
			out[name] = sets[i]
		}
		return out
	}
	d := &unicodeData{
		generalCategory:  resolve(file.GeneralCategory),
		script:           resolve(file.Script),
		scriptExtensions: resolve(file.ScriptExtensions),
		binary:           resolve(file.Binary),
		strings:          make(map[string]stringProperty, len(file.Strings)+1),
		equivalents:      make(map[rune][]rune, len(file.Fold)),
		fold:             make(map[rune]rune, len(file.Fold)/2),
		unfoldedUnits:    make(map[rune]bool, len(file.UnfoldedUnits)),
	}
	var emoji stringProperty
	for name, p := range file.Strings {
		d.strings[name] = stringProperty{sets[p.Set], p.Strings}
		emoji.set = append(emoji.set, sets[p.Set]...)
		emoji.strings = append(emoji.strings, p.Strings...)
	}
	emoji.set = newCodePointSet(emoji.set)
	d.strings["RGI_Emoji"] = emoji

	for i := 0; i < len(file.Fold); i += 2 {
		c, target := file.Fold[i], file.Fold[i+1]
		d.fold[c] = target
		if d.equivalents[target] == nil {
			d.equivalents[target] = []rune{target}
		}
		d.equivalents[target] = append(d.equivalents[target], c)
	}
	for c, target := range d.fold {
		d.equivalents[c] = d.equivalents[target]
	}
	for c := range d.equivalents {
		d.cased = append(d.cased, c)
	}
	slices.Sort(d.cased)
	for _, c := range file.UnfoldedUnits {
		d.unfoldedUnits[c] = true
	}
	return d
})

// lookup resolves the name (and value, if hasValue) of a property escape.
func (d *unicodeData) lookup(name, value string, hasValue bool) (codePointSet, bool) {
	var set codePointSet
	var ok bool
	if hasValue {
		switch name {
		case "General_Category", "gc":
			set, ok = d.generalCategory[value]
		case "Script", "sc":
			set, ok = d.script[value]
		case "Script_Extensions", "scx":
			set, ok = d.scriptExtensions[value]
		}
		return set, ok
	}
	if set, ok = d.generalCategory[name]; !ok {
		set, ok = d.binary[name]
	}
	return set, ok
}

func isIdentifierStart(c rune) bool {
	return c == '$' || c == '_' || loadUnicodeData().binary["ID_Start"].contains(c)
}

func isIdentifierPart(c rune) bool {
	return c == '$' || c == '_' || c == 0x200C || c == 0x200D || loadUnicodeData().binary["ID_Continue"].contains(c)
}

// foldCase returns a character that all case-insensitive equivalents of c
// share. Without Unicode mode, c is a code unit.
func foldCase(c rune, unicodeMode bool) rune {
	d := loadUnicodeData()
	if !unicodeMode && d.unfoldedUnits[c] {
		return c
	}
	if target, ok := d.fold[c]; ok {
		return target
	}
	return c
}

// caseEquivalents returns the characters that match c case-insensitively, c
// included.
func caseEquivalents(c rune, unicodeMode bool) codePointSet {
	return closeOverCase(codePointSet{{c, c}}, unicodeMode)
}

// closeOverCase adds the case-insensitive equivalents of all members.
func closeOverCase(set codePointSet, unicodeMode bool) codePointSet {
	d := loadUnicodeData()
	out := slices.Clone(set)
	for _, r := range set {
		i, _ := slices.BinarySearch(d.cased, r.from)
		for ; i < len(d.cased) && d.cased[i] <= r.to; i++ {
			c := d.cased[i]
			if !unicodeMode && (c > 0xFFFF || d.unfoldedUnits[c]) {
				continue
			}
			for _, e := range d.equivalents[c] {
				if unicodeMode || e <= 0xFFFF && !d.unfoldedUnits[e] {
					out = append(out, codePointRange{e, e})
				}
			}
		}
	}
	return newCodePointSet(out)
}
