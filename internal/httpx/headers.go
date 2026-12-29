package httpx

import (
	"slices"
	"strings"
)

// HeaderLine is one header field as it appears on the wire.
type HeaderLine struct{ Name, Value string }

// Headers is the merged view of header fields that the Fetch standard defines:
// names are lowercase, the values of a repeated name are joined with ", ", and
// enumeration is sorted by name. Only set-cookie keeps one line per value. The
// zero value is empty and ready to use.
type Headers struct{ lines []HeaderLine }

// NewHeaders merges lines.
func NewHeaders(lines []HeaderLine) *Headers {
	h := &Headers{lines: make([]HeaderLine, 0, len(lines))}
	for _, line := range lines {
		h.Append(line.Name, line.Value)
	}
	return h
}

// find returns the range of lines with the given lowercase name.
func (h *Headers) find(name string) (start, end int) {
	start, _ = slices.BinarySearchFunc(h.lines, name, func(line HeaderLine, name string) int {
		return strings.Compare(line.Name, name)
	})
	for end = start; end < len(h.lines) && h.lines[end].Name == name; end++ {
	}
	return start, end
}

// Append adds a value to name.
func (h *Headers) Append(name, value string) {
	name = strings.ToLower(name)
	start, end := h.find(name)
	if start < end && name != "set-cookie" {
		h.lines[start].Value += ", " + value
		return
	}
	h.lines = slices.Insert(h.lines, end, HeaderLine{name, value})
}

// Set replaces all values of name.
func (h *Headers) Set(name, value string) {
	h.Delete(name)
	h.Append(name, value)
}

// Delete removes name.
func (h *Headers) Delete(name string) {
	start, end := h.find(strings.ToLower(name))
	h.lines = slices.Delete(h.lines, start, end)
}

// Get returns the joined value of name.
func (h *Headers) Get(name string) (value string, ok bool) {
	start, end := h.find(strings.ToLower(name))
	if start == end {
		return "", false
	}
	values := make([]string, 0, end-start)
	for _, line := range h.lines[start:end] {
		values = append(values, line.Value)
	}
	return strings.Join(values, ", "), true
}

// Has reports whether name is present.
func (h *Headers) Has(name string) bool {
	_, ok := h.Get(name)
	return ok
}

// Lines returns a copy of the fields in enumeration order.
func (h *Headers) Lines() []HeaderLine { return slices.Clone(h.lines) }
