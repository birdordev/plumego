package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Unqualified names in family primers can refer to a subordinate package.
// Resolve them against production declarations in that family only.
func extensionConstructors(root string) (map[string]bool, error) {
	names := make(map[string]bool)
	base := filepath.Join(root, "x")
	err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Contains(src, []byte("func New")) {
			return nil
		}
		rel, err := filepath.Rel(base, path)
		if err != nil {
			return err
		}
		family, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
		file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "New") {
				names[family+"."+fn.Name.Name] = true
			}
		}
		return nil
	})
	return names, err
}

var constructorName = regexp.MustCompile("`(New[A-Z][a-zA-Z0-9_]*)(?:[(][)])?`")

func checkConstructors(doc string, line int, text string, names map[string]bool) error {
	path := strings.TrimPrefix(filepath.ToSlash(doc), "docs/modules/")
	if !strings.HasPrefix(path, "x/") {
		return nil
	}
	family, _, _ := strings.Cut(strings.TrimPrefix(path, "x/"), "/")
	for _, m := range constructorName.FindAllStringSubmatch(text, -1) {
		if !names[family+"."+m[1]] {
			return fmt.Errorf("%s:%d: unknown x/%s constructor %s", doc, line, family, m[1])
		}
	}
	return nil
}
