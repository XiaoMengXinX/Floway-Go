//go:build ignore

// Writes idna.gz, the Unicode data of internationalized domain names.
//
//	go run gen/main.go <dir with the files named below>
//
// IdnaMappingTable.txt comes from the idna directory of a Unicode version, and
// the rest from its ucd directory.
package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const codePoints = 0x110000

// The bits of a code point's properties, as idna_table.go reads them.
const (
	statusShift  = 0
	bidiShift    = 2
	joiningShift = 6
	markShift    = 9
	classShift   = 10
)

var (
	statuses = map[string]uint32{"disallowed": 0, "valid": 1, "deviation": 1, "ignored": 2, "mapped": 3}
	// Classes that the Bidi Rule does not mention have the value 0.
	bidiClasses = map[string]uint32{
		"L": 1, "R": 2, "AL": 3, "AN": 4, "EN": 5, "ES": 6, "CS": 7, "ET": 8, "ON": 9, "BN": 10, "NSM": 11,
		"Left_To_Right": 1, "Right_To_Left": 2, "Arabic_Letter": 3, "European_Terminator": 8,
	}
	joiningTypes = map[string]uint32{"U": 0, "C": 0, "L": 1, "R": 2, "D": 3, "T": 4}

	missing = regexp.MustCompile(`^# @missing: (.*)`)
)

func main() {
	log.SetFlags(0)
	properties := make([]uint32, codePoints)
	set := func(first, last rune, shift int, width int, value uint32) {
		for r := first; r <= last; r++ {
			properties[r] = properties[r]&^((1<<width-1)<<shift) | value<<shift
		}
	}

	type mapping struct {
		from rune
		to   []rune
	}
	var mappings, decompositions []mapping
	for _, fields := range records("IdnaMappingTable.txt") {
		first, last := codePointRange(fields[0])
		status, ok := statuses[fields[1]]
		if !ok {
			log.Fatalf("unknown status %s", fields[1])
		}
		set(first, last, statusShift, 2, status)
		if fields[1] == "mapped" {
			for r := first; r <= last; r++ {
				mappings = append(mappings, mapping{r, sequence(fields[2])})
			}
		}
	}
	for _, fields := range records("DerivedBidiClass.txt") {
		first, last := codePointRange(fields[0])
		set(first, last, bidiShift, 4, bidiClasses[fields[1]])
	}
	for _, fields := range records("DerivedJoiningType.txt") {
		first, last := codePointRange(fields[0])
		set(first, last, joiningShift, 3, joiningTypes[fields[1]])
	}
	for _, fields := range records("DerivedGeneralCategory.txt") {
		if strings.HasPrefix(fields[1], "M") {
			first, last := codePointRange(fields[0])
			set(first, last, markShift, 1, 1)
		}
	}
	for _, fields := range records("DerivedCombiningClass.txt") {
		class, err := strconv.ParseUint(fields[1], 10, 8)
		if err != nil {
			continue // a @missing line, which has the name of class 0
		}
		first, last := codePointRange(fields[0])
		set(first, last, classShift, 8, uint32(class))
	}

	excluded := map[rune]bool{}
	for _, fields := range records("DerivedNormalizationProps.txt") {
		if fields[1] == "Full_Composition_Exclusion" {
			first, last := codePointRange(fields[0])
			for r := first; r <= last; r++ {
				excluded[r] = true
			}
		}
	}
	for _, fields := range records("UnicodeData.txt") {
		if decomposition := fields[5]; decomposition != "" && decomposition[0] != '<' {
			r, _ := codePointRange(fields[0])
			decompositions = append(decompositions, mapping{r, sequence(decomposition)})
		}
	}

	// Runs of code points with equal properties: length and properties.
	var out []byte
	for first := 0; first < codePoints; {
		last := first
		for last < codePoints && properties[last] == properties[first] {
			last++
		}
		out = binary.AppendUvarint(out, uint64(last-first))
		out = binary.AppendUvarint(out, uint64(properties[first]))
		first = last
	}
	// Mappings: count, then for each the distance to the one before, and length
	// and code points of the result.
	appendMapping := func(m mapping, previous rune) {
		out = binary.AppendUvarint(out, uint64(m.from-previous))
		out = binary.AppendUvarint(out, uint64(len(m.to)))
		for _, r := range m.to {
			out = binary.AppendUvarint(out, uint64(r))
		}
	}
	for _, list := range [][]mapping{mappings, decompositions} {
		slices.SortFunc(list, func(a, b mapping) int { return int(a.from - b.from) })
		out = binary.AppendUvarint(out, uint64(len(list)))
		previous := rune(0)
		for _, m := range list {
			appendMapping(m, previous)
			previous = m.from
		}
	}
	// The decompositions that composition does not reverse.
	var exclusions []rune
	for _, m := range decompositions {
		if excluded[m.from] {
			exclusions = append(exclusions, m.from)
		}
	}
	out = binary.AppendUvarint(out, uint64(len(exclusions)))
	for _, r := range exclusions {
		out = binary.AppendUvarint(out, uint64(r))
	}

	var packed bytes.Buffer
	w, _ := gzip.NewWriterLevel(&packed, gzip.BestCompression)
	w.Write(out)
	w.Close()
	if err := os.WriteFile("idna.gz", packed.Bytes(), 0o644); err != nil {
		log.Fatal(err)
	}
}

// records returns the fields of every data line. The lines with default values
// come before those that override them.
func records(name string) [][]string {
	data, err := os.ReadFile(filepath.Join(os.Args[1], name))
	if err != nil {
		log.Fatal(err)
	}
	var out [][]string
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := scanner.Text()
		if match := missing.FindStringSubmatch(line); match != nil {
			line = match[1]
		}
		line, _, _ = strings.Cut(line, "#")
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		fields := strings.Split(line, ";")
		for i := range fields {
			fields[i] = strings.TrimSpace(fields[i])
		}
		out = append(out, fields)
	}
	if err := scanner.Err(); err != nil {
		log.Fatal(err)
	}
	return out
}

func codePointRange(text string) (first, last rune) {
	start, end, isRange := strings.Cut(text, "..")
	if !isRange {
		end = start
	}
	return codePoint(start), codePoint(end)
}

func sequence(text string) []rune {
	var out []rune
	for field := range strings.FieldsSeq(text) {
		out = append(out, codePoint(field))
	}
	return out
}

func codePoint(text string) rune {
	value, err := strconv.ParseUint(text, 16, 32)
	if err != nil {
		log.Fatal(err)
	}
	return rune(value)
}
