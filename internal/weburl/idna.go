package weburl

import (
	"slices"
	"strings"
	"unicode/utf8"
)

const acePrefix = "xn--"

// domainToASCII is the ToASCII operation of UTS #46 with the parameters of the
// URL Standard: non-transitional, and lenient about hyphens, lengths and ASCII
// characters. A domain that is ASCII already is only lowered, for the sake of
// existing hosts: its Punycode labels are not validated.
func domainToASCII(domain string) (string, bool) {
	if isASCII(domain) {
		return strings.ToLower(domain), true
	}
	t := loadIDNATable()
	text, ok := t.mapText([]rune(domain))
	if !ok {
		return "", false
	}
	labels := strings.Split(string(t.normalize(text)), ".")
	decoded := make([][]rune, len(labels))
	bidi := false
	for i, label := range labels {
		text := []rune(label)
		if encoded, ok := strings.CutPrefix(label, acePrefix); ok {
			if text, ok = t.decodeLabel(encoded); !ok {
				return "", false
			}
		} else if !isASCII(label) {
			labels[i] = acePrefix + punycodeEncode(text)
		}
		if !t.isValidLabel(text) {
			return "", false
		}
		decoded[i] = text
		bidi = bidi || slices.ContainsFunc(text, t.isRightToLeft)
	}
	if bidi {
		for _, label := range decoded {
			if !t.satisfiesBidiRule(label) {
				return "", false
			}
		}
	}
	return strings.Join(labels, "."), true
}

func isASCII(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r >= utf8.RuneSelf })
}

func (t *idnaTable) mapText(text []rune) ([]rune, bool) {
	out := make([]rune, 0, len(text))
	for _, r := range text {
		switch t.lookup(r).status() {
		case disallowed:
			return nil, false
		case valid:
			out = append(out, r)
		case mapped:
			out = append(out, t.mappings[r]...)
		}
	}
	return out, true
}

// decodeLabel decodes a Punycode label, which must have needed the encoding,
// be normalized and not look encoded itself.
func (t *idnaTable) decodeLabel(encoded string) ([]rune, bool) {
	if !isASCII(encoded) {
		return nil, false
	}
	label, ok := punycodeDecode(encoded)
	if !ok || isASCII(string(label)) || strings.HasPrefix(string(label), acePrefix) {
		return nil, false
	}
	return label, slices.Equal(t.normalize(label), label)
}

// isValidLabel checks the validity criteria of UTS #46 section 4.1, except for
// the form of the label and the Bidi Rule.
func (t *idnaTable) isValidLabel(label []rune) bool {
	for i, r := range label {
		p := t.lookup(r)
		if p.status() != valid || i == 0 && p.isMark() || isJoiner(r) && !t.isJoinerAllowed(label, i) {
			return false
		}
	}
	return true
}

func isJoiner(r rune) bool { return r == 0x200C || r == 0x200D }

// isJoinerAllowed applies the CONTEXTJ rules of RFC 5892 appendix A.
func (t *idnaTable) isJoinerAllowed(label []rune, i int) bool {
	if i > 0 && t.lookup(label[i-1]).class() == virama {
		return true
	}
	if label[i] != 0x200C {
		return false
	}
	// The non-joiner may separate characters that would be joined otherwise.
	before := t.joiningNeighbor(slices.Backward(label[:i]))
	after := t.joiningNeighbor(slices.All(label[i+1:]))
	return (before == joiningLeft || before == joiningDual) && (after == joiningRight || after == joiningDual)
}

func (t *idnaTable) joiningNeighbor(label func(func(int, rune) bool)) joiningType {
	for _, r := range label {
		if joining := t.lookup(r).joining(); joining != joiningTransparent {
			return joining
		}
	}
	return joiningNone
}

func (t *idnaTable) isRightToLeft(r rune) bool {
	class := t.lookup(r).bidi()
	return class == bidiR || class == bidiAL || class == bidiAN
}

// satisfiesBidiRule checks a label of a domain that has right-to-left characters
// as RFC 5893 section 2 requires.
func (t *idnaTable) satisfiesBidiRule(label []rune) bool {
	if len(label) == 0 {
		return true
	}
	var present [bidiNSM + 1]bool
	last := bidiOther
	for _, r := range label {
		class := t.lookup(r).bidi()
		present[class] = true
		if class != bidiNSM {
			last = class
		}
	}
	if present[bidiOther] {
		return false
	}
	switch t.lookup(label[0]).bidi() {
	case bidiL:
		return !present[bidiR] && !present[bidiAL] && !present[bidiAN] && (last == bidiL || last == bidiEN)
	case bidiR, bidiAL:
		return !present[bidiL] && !(present[bidiAN] && present[bidiEN]) &&
			(last == bidiR || last == bidiAL || last == bidiAN || last == bidiEN)
	}
	return false
}
