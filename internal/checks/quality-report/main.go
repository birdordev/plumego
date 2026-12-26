// Command quality-report reports review candidates and optionally enforces the decision limit.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type finding struct {
	Location  string `json:"location"`
	Function  string `json:"function"`
	Kind      string `json:"kind"`
	Decisions int    `json:"decisions,omitempty"`
	Original  string `json:"original,omitempty"`
}

const decisionLimit = 20

func main() {
	check := flag.Bool("check", false, "fail on functions at or above the decision limit")
	flag.Parse()
	rows, err := scan(flag.Args())
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(rows)
	}
	if err == nil && *check {
		err = checkComplexity(rows, os.Stderr)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func scan(roots []string) ([]finding, error) {
	r := report{rows: []finding{}, bodies: make(map[string]string)}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if strings.HasPrefix(entry.Name(), ".") || entry.Name() == "testdata" || entry.Name() == "vendor" {
					return filepath.SkipDir
				}
				return nil
			}
			if !entry.Type().IsRegular() || !strings.HasSuffix(path, ".go") {
				return nil
			}
			return r.file(path)
		})
		if err != nil {
			return nil, err
		}
	}
	return r.rows, nil
}

type report struct {
	rows   []finding
	bodies map[string]string
}

func (r *report) file(path string) error {
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, path, nil, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	if ast.IsGenerated(file) {
		return nil
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		if err := r.function(path, set, fn); err != nil {
			return err
		}
	}
	return nil
}

func (r *report) function(path string, set *token.FileSet, fn *ast.FuncDecl) error {
	start := set.Position(fn.Pos())
	loc := start.String()
	name := fn.Name.Name
	decisions := 0
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt, *ast.CaseClause, *ast.CommClause:
			decisions++
		case *ast.BinaryExpr:
			if v.Op == token.LAND || v.Op == token.LOR {
				decisions++
			}
		case *ast.CallExpr:
			if sel, ok := v.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Sleep" && strings.HasSuffix(path, "_test.go") {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "time" {
					r.rows = append(r.rows, finding{Location: set.Position(n.Pos()).String(), Function: name, Kind: "test_sleep"})
				}
			}
		}
		return true
	})
	if decisions >= decisionLimit {
		r.rows = append(r.rows, finding{Location: loc, Function: name, Kind: "branch_count", Decisions: decisions})
	}
	if set.Position(fn.End()).Line-start.Line+1 < 15 {
		return nil
	}
	var body bytes.Buffer
	if err := format.Node(&body, set, fn.Body); err != nil {
		return err
	}
	key := body.String()
	if first, ok := r.bodies[key]; ok {
		r.rows = append(r.rows, finding{Location: loc, Function: name, Kind: "duplicate_body", Original: first})
	} else {
		r.bodies[key] = loc
	}
	return nil
}

func checkComplexity(rows []finding, diagnostics io.Writer) error {
	count := 0
	for _, row := range rows {
		if row.Kind != "branch_count" || row.Decisions < decisionLimit {
			continue
		}
		count++
		if _, err := fmt.Fprintf(diagnostics, "%s: %s has %d decisions (maximum %d)\n", row.Location, row.Function, row.Decisions, decisionLimit-1); err != nil {
			return fmt.Errorf("write complexity diagnostic: %w", err)
		}
	}
	if count > 0 {
		return fmt.Errorf("%d functions exceed the decision limit", count)
	}
	return nil
}
