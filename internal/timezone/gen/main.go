//go:build ignore

// Writes zones.gz, the compiled time zone database.
//
//	go run gen/main.go <dir with an unpacked tzdata release>
//
// It needs the zic command, which most systems have. The file "factory" is left
// out because ICU does not know its zone.
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	log.SetFlags(0)
	compiled, err := os.MkdirTemp("", "zones")
	check(err)
	defer os.RemoveAll(compiled)

	args := []string{"-b", "slim", "-d", compiled}
	for _, name := range strings.Fields("africa antarctica asia australasia europe northamerica southamerica etcetera backward") {
		args = append(args, filepath.Join(os.Args[1], name))
	}
	output, err := exec.Command("zic", append(args, filepath.Join("gen", "legacy"))...).CombinedOutput()
	if err != nil {
		log.Fatalf("zic: %v\n%s", err, output)
	}

	// For each distinct zone: its names, separated by spaces, and its data.
	var order []string
	names := map[string][]string{}
	check(filepath.WalkDir(compiled, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if names[string(data)] == nil {
			order = append(order, string(data))
		}
		name, err := filepath.Rel(compiled, path)
		names[string(data)] = append(names[string(data)], filepath.ToSlash(name))
		return err
	}))
	var out []byte
	for _, data := range order {
		for _, text := range []string{strings.Join(names[data], " "), data} {
			out = binary.AppendUvarint(out, uint64(len(text)))
			out = append(out, text...)
		}
	}

	var packed bytes.Buffer
	w, err := gzip.NewWriterLevel(&packed, gzip.BestCompression)
	check(err)
	_, err = w.Write(out)
	check(err)
	check(w.Close())
	check(os.WriteFile("zones.gz", packed.Bytes(), 0o644))
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
