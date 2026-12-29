package jsregexp

import "strings"

type flags struct {
	hasIndices, global, ignoreCase, multiline, dotAll, unicode, unicodeSets, sticky bool
}

func parseFlags(s string) (flags, bool) {
	var f flags
	for _, c := range s {
		var flag *bool
		switch c {
		case 'd':
			flag = &f.hasIndices
		case 'g':
			flag = &f.global
		case 'i':
			flag = &f.ignoreCase
		case 'm':
			flag = &f.multiline
		case 's':
			flag = &f.dotAll
		case 'u':
			flag = &f.unicode
		case 'v':
			flag = &f.unicodeSets
		case 'y':
			flag = &f.sticky
		default:
			return flags{}, false
		}
		if *flag {
			return flags{}, false
		}
		*flag = true
	}
	return f, !(f.unicode && f.unicodeSets)
}

// String returns the flags in the order of the JavaScript flags property.
func (f flags) String() string {
	var b strings.Builder
	for _, flag := range []struct {
		set  bool
		name byte
	}{
		{f.hasIndices, 'd'}, {f.global, 'g'}, {f.ignoreCase, 'i'}, {f.multiline, 'm'},
		{f.dotAll, 's'}, {f.unicode, 'u'}, {f.unicodeSets, 'v'}, {f.sticky, 'y'},
	} {
		if flag.set {
			b.WriteByte(flag.name)
		}
	}
	return b.String()
}
