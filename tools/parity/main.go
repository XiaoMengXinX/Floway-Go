// Command parity checks that every reference symbol listed in docs/parity is
// mapped to a Go declaration that exists, or carries a note explaining why the
// Go runtime needs no counterpart.
//
// Usage: go run ./tools/parity [module ...]
package main

import (
	"bufio"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const columns = 7

func main() {
	declared, err := goSymbols("internal", "cmd")
	if err != nil {
		fatal(err)
	}
	files, err := filepath.Glob("docs/parity/*.tsv")
	if err != nil {
		fatal(err)
	}
	var total, mapped, explained, failures int
	for _, file := range files {
		module := strings.TrimSuffix(filepath.Base(file), ".tsv")
		if len(os.Args) > 1 && !slices.Contains(os.Args[1:], module) {
			continue
		}
		rows, err := readRows(file)
		if err != nil {
			fatal(err)
		}
		for i, row := range rows {
			total++
			where := fmt.Sprintf("%s:%d %s %s", file, i+2, row[0], row[1])
			goSymbol, note := strings.TrimSpace(row[5]), strings.TrimSpace(row[6])
			if goSymbol == "" {
				if note == "" {
					failures++
					fmt.Println("UNMAPPED", where)
				} else {
					explained++
				}
				continue
			}
			ok := true
			for symbol := range strings.SplitSeq(goSymbol, ",") {
				if !declared[strings.TrimSpace(symbol)] {
					ok = false
					failures++
					fmt.Println("MISSING ", where, "->", strings.TrimSpace(symbol))
				}
			}
			if ok {
				mapped++
			}
		}
	}
	fmt.Printf("total=%d mapped=%d explained=%d failures=%d\n", total, mapped, explained, failures)
	if failures > 0 {
		os.Exit(1)
	}
}

func readRows(file string) ([][]string, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var rows [][]string
	scanner := bufio.NewScanner(f)
	scanner.Buffer(nil, 1<<20)
	scanner.Scan()
	for scanner.Scan() {
		row := strings.Split(scanner.Text(), "\t")
		if len(row) != columns {
			return nil, fmt.Errorf("%s:%d: want %d columns, got %d", file, len(rows)+2, columns, len(row))
		}
		rows = append(rows, row)
	}
	return rows, scanner.Err()
}

// goSymbols returns names written as "<package dir>.Name" and
// "<package dir>.Type.Method", with "internal/" stripped from the directory.
func goSymbols(roots ...string) (map[string]bool, error) {
	symbols := map[string]bool{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			collect(symbols, strings.TrimPrefix(filepath.ToSlash(filepath.Dir(path)), "internal/"), file)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return symbols, nil
}

func collect(symbols map[string]bool, pkg string, file *ast.File) {
	for _, decl := range file.Decls {
		switch decl := decl.(type) {
		case *ast.FuncDecl:
			name := decl.Name.Name
			if decl.Recv != nil {
				name = receiver(decl.Recv.List[0].Type) + "." + name
			}
			symbols[pkg+"."+name] = true
		case *ast.GenDecl:
			for _, spec := range decl.Specs {
				switch spec := spec.(type) {
				case *ast.TypeSpec:
					symbols[pkg+"."+spec.Name.Name] = true
				case *ast.ValueSpec:
					for _, name := range spec.Names {
						symbols[pkg+"."+name.Name] = true
					}
				}
			}
		}
	}
}

func receiver(expr ast.Expr) string {
	switch expr := expr.(type) {
	case *ast.StarExpr:
		return receiver(expr.X)
	case *ast.IndexExpr:
		return receiver(expr.X)
	case *ast.IndexListExpr:
		return receiver(expr.X)
	case *ast.Ident:
		return expr.Name
	}
	return ""
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(2)
}
