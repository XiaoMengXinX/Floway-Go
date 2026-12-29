//go:build ignore

// Writes root.gz, the collation table of the CLDR root locale.
//
//	go run gen/main.go <dir with allkeys_CLDR.txt, FractionalUCA.txt and UnicodeData.txt>
//
// The files come from CLDR (common/uca) and the UCD of the same Unicode version.
// Mappings for text that canonical decomposition removes are left out.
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
	"strconv"
	"strings"

	"golang.org/x/text/unicode/norm"
)

var (
	siniform = regexp.MustCompile(`^([0-9A-F]+); .*\t\[FB0[0-5]\.`)
	mapping  = regexp.MustCompile(`^([0-9A-F ]+?)\s*;\s*(\S+)`)
	element  = regexp.MustCompile(`\[[.*]([0-9A-F]{4})\.([0-9A-F]{4})\.([0-9A-F]{4})\]`)
	radical  = regexp.MustCompile(`^\[radical \d+'*=[^:]*:(.*)\]$`)
)

func main() {
	log.SetFlags(0)
	var out []byte
	section := func(count int, values []uint64) {
		out = binary.AppendUvarint(out, uint64(count))
		for _, value := range values {
			out = binary.AppendUvarint(out, value)
		}
	}

	// Mappings: length and code points, count and weights of the elements.
	var values []uint64
	count := 0
	for line := range lines("allkeys_CLDR.txt") {
		match := mapping.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		var text []rune
		for field := range strings.FieldsSeq(match[1]) {
			text = append(text, rune(hex(field)))
		}
		if norm.NFD.String(string(text)) != string(text) {
			continue
		}
		values = append(values, uint64(len(text)))
		for _, r := range text {
			values = append(values, uint64(r))
		}
		elements := element.FindAllStringSubmatch(match[2], -1)
		values = append(values, uint64(len(elements)))
		for _, e := range elements {
			values = append(values, hex(e[1]), hex(e[2]), hex(e[3]))
		}
		count++
	}
	section(count, values)

	// Tangut, Nüshu, Khitan and Seal characters in order, as ranges.
	values = nil
	for line := range lines("FractionalUCA.txt") {
		match := siniform.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		r := hex(match[1])
		if n := len(values); n > 0 && values[n-1] == r-1 {
			values[n-1] = r
		} else {
			values = append(values, r, r)
		}
	}
	section(len(values)/2, values)

	// Han characters in radical-stroke order, as ranges.
	values = nil
	count = 0
	for line := range lines("FractionalUCA.txt") {
		match := radical.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		characters := []rune(match[1])
		for i := 0; i < len(characters); i++ {
			first, last := characters[i], characters[i]
			if i+2 < len(characters) && characters[i+1] == '-' {
				last = characters[i+2]
				i += 2
			}
			values = append(values, uint64(first), uint64(last))
			count++
		}
	}
	section(count, values)

	// The zero of every run of decimal digits.
	values = nil
	for line := range lines("UnicodeData.txt") {
		if fields := strings.Split(line, ";"); fields[2] == "Nd" && fields[6] == "0" {
			values = append(values, hex(fields[0]))
		}
	}
	section(len(values), values)

	// Canonical combining classes, which are newer than those of x/text.
	values = nil
	for line := range lines("UnicodeData.txt") {
		fields := strings.Split(line, ";")
		if class, err := strconv.ParseUint(fields[3], 10, 8); err != nil {
			log.Fatal(err)
		} else if class != 0 {
			values = append(values, hex(fields[0]), class)
		}
	}
	section(len(values)/2, values)

	var packed bytes.Buffer
	w, _ := gzip.NewWriterLevel(&packed, gzip.BestCompression)
	w.Write(out)
	w.Close()
	if err := os.WriteFile("root.gz", packed.Bytes(), 0o644); err != nil {
		log.Fatal(err)
	}
}

func hex(text string) uint64 {
	value, err := strconv.ParseUint(text, 16, 32)
	if err != nil {
		log.Fatal(err)
	}
	return value
}

func lines(name string) func(yield func(string) bool) {
	data, err := os.ReadFile(filepath.Join(os.Args[1], name))
	if err != nil {
		log.Fatal(err)
	}
	return func(yield func(string) bool) {
		scanner := bufio.NewScanner(bytes.NewReader(data))
		scanner.Buffer(nil, 1<<20)
		for scanner.Scan() {
			if !yield(scanner.Text()) {
				return
			}
		}
	}
}
