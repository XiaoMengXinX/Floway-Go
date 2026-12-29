package jsregexp

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strconv"
	"testing"
)

// wideString is a string that the corpus writes as an array of UTF-16 code
// units if it contains lone surrogates.
type wideString string

func (w *wideString) UnmarshalJSON(data []byte) error {
	if data[0] != '[' {
		return json.Unmarshal(data, (*string)(w))
	}
	var units []uint16
	err := json.Unmarshal(data, &units)
	*w = wideString(encodeWTF8(units))
	return err
}

type corpusEntry struct {
	pattern, flags string
	err            string // expected error, if matches is nil
	matches        []corpusMatch
}

type corpusMatch struct {
	subject   string
	lastIndex int
	matched   bool
	offsets   []int
	names     []corpusName
}

type corpusName struct {
	name string
	text *wideString
}

func tuple(data []byte, fields ...any) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	for i, field := range fields {
		if err := json.Unmarshal(raw[i], field); err != nil {
			return err
		}
	}
	return nil
}

func (e *corpusEntry) UnmarshalJSON(data []byte) error {
	var outcome json.RawMessage
	if err := tuple(data, (*wideString)(&e.pattern), (*wideString)(&e.flags), &outcome); err != nil {
		return err
	}
	if outcome[0] == '"' || outcome[1] >= '0' && outcome[1] <= '9' {
		return json.Unmarshal(outcome, (*wideString)(&e.err))
	}
	return json.Unmarshal(outcome, &e.matches)
}

func (m *corpusMatch) UnmarshalJSON(data []byte) error {
	var match json.RawMessage
	if err := tuple(data, (*wideString)(&m.subject), &m.lastIndex, &match); err != nil {
		return err
	}
	if string(match) == "null" {
		return nil
	}
	m.matched = true
	return tuple(match, &m.offsets, &m.names)
}

func (n *corpusName) UnmarshalJSON(data []byte) error {
	return tuple(data, (*wideString)(&n.name), &n.text)
}

func readCorpus(t *testing.T) []corpusEntry {
	t.Helper()
	path := "testdata/corpus.json.gz"
	if override := os.Getenv("JSREGEXP_CORPUS"); override != "" {
		path = override
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var entries []corpusEntry
	for d := json.NewDecoder(r); ; {
		var e corpusEntry
		if err := d.Decode(&e); err == io.EOF {
			return entries
		} else if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, e)
	}
}

// TestCorpus compares errors and matches with those recorded from Node.
func TestCorpus(t *testing.T) {
	const shards = 8
	entries := readCorpus(t)
	for shard := range shards {
		t.Run(strconv.Itoa(shard), func(t *testing.T) {
			t.Parallel()
			for i := shard; i < len(entries); i += shards {
				checkEntry(t, entries[i])
			}
		})
	}
}

func checkEntry(t *testing.T, e corpusEntry) {
	t.Helper()
	ctx := t.Context()
	re, err := Compile(e.pattern, e.flags)
	if e.matches == nil {
		var syntaxError *SyntaxError
		if !errors.As(err, &syntaxError) || err.Error() != e.err {
			t.Errorf("Compile(%+q, %q): error %+q, want %+q", e.pattern, e.flags, err, e.err)
		}
		return
	}
	if err != nil {
		t.Errorf("Compile(%+q, %q): %+q", e.pattern, e.flags, err)
		return
	}
	for _, want := range e.matches {
		got, err := re.Exec(ctx, want.subject, want.lastIndex)
		if err != nil {
			t.Errorf("/%+q/%s.Exec(%+q): %v", e.pattern, e.flags, want.subject, err)
			continue
		}
		checkMatch(t, e, want, got)
		if want.lastIndex != 0 {
			continue
		}
		if matched, err := re.Test(ctx, want.subject); err != nil || matched != want.matched {
			t.Errorf("/%+q/%s.Test(%+q) = %v, %v", e.pattern, e.flags, want.subject, matched, err)
		}
	}
}

func checkMatch(t *testing.T, e corpusEntry, want corpusMatch, got *Match) {
	t.Helper()
	if got == nil {
		if want.matched {
			t.Errorf("/%+q/%s.Exec(%+q, %d) = nil, want %v", e.pattern, e.flags, want.subject, want.lastIndex, want.offsets)
		}
		return
	}
	var offsets []int
	units := decodeUTF16(want.subject)
	for _, g := range got.Groups {
		if !g.Matched {
			offsets = append(offsets, -1, -1)
			continue
		}
		offsets = append(offsets, g.Start, g.End)
		if text := encodeWTF8(units[g.Start:g.End]); text != g.Text {
			t.Errorf("/%+q/%s.Exec(%+q): text %+q, want %+q", e.pattern, e.flags, want.subject, g.Text, text)
		}
	}
	if !slices.Equal(offsets, want.offsets) {
		t.Errorf("/%+q/%s.Exec(%+q, %d) = %v, want %v", e.pattern, e.flags, want.subject, want.lastIndex, offsets, want.offsets)
		return
	}
	for _, n := range want.names {
		text, matched := got.Named(n.name)
		if matched != (n.text != nil) || matched && text != string(*n.text) {
			t.Errorf("/%+q/%s.Exec(%+q).Named(%q) = %+q, %v", e.pattern, e.flags, want.subject, n.name, text, matched)
		}
	}
}
