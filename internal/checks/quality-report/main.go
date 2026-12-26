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
	Clock     string `json:"clock,omitempty"`
	ID        string `json:"id,omitempty"`
	Location  string `json:"location"`
	Function  string `json:"function"`
	Kind      string `json:"kind"`
	Decisions int    `json:"decisions,omitempty"`
	Original  string `json:"original,omitempty"`
}

const decisionLimit = 20

func main() {
	check := flag.Bool("check", false, "fail on functions at or above the decision limit")
	baseline := flag.String("baseline", "", "extension decision limits")
	waits := flag.String("waits", "", "reviewed extension test waits")
	flag.Parse()
	rows, err := scan(flag.Args())
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(rows)
	}
	if err == nil && *check {
		var limits map[string]int
		if *baseline != "" {
			limits, err = readLimits(*baseline)
		}
		if err == nil {
			err = checkComplexity(rows, os.Stderr, limits)
		}
		if err == nil && *waits != "" {
			err = checkWaits(rows, *waits)
		}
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
	var virtual map[token.Pos]bool
	clockName := "time"
	if strings.HasSuffix(path, "_test.go") {
		virtual = virtualSleeps(file)
		for _, imp := range file.Imports {
			if imp.Path.Value == `"time"` && imp.Name != nil {
				clockName = imp.Name.Name
			}
		}
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		if err := r.function(path, set, fn, virtual, clockName); err != nil {
			return err
		}
	}
	return nil
}

func (r *report) function(path string, set *token.FileSet, fn *ast.FuncDecl, virtual map[token.Pos]bool, clockName string) error {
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
			if strings.HasSuffix(path, "_test.go") && isSleep(v.Fun, clockName) {
				clock := "review"
				if virtual[n.Pos()] {
					clock = "synctest"
				}
				r.rows = append(r.rows, finding{ID: functionID(path, set, fn), Location: set.Position(n.Pos()).String(), Function: name, Kind: "test_sleep", Clock: clock})
			}
		}
		return true
	})
	if decisions >= decisionLimit {
		r.rows = append(r.rows, finding{ID: functionID(path, set, fn), Location: loc, Function: name, Kind: "branch_count", Decisions: decisions})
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

func isSleep(expr ast.Expr, clockName string) bool {
	if clockName == "." {
		id, ok := expr.(*ast.Ident)
		return ok && id.Name == "Sleep"
	}
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Sleep" {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == clockName
}

func functionID(path string, set *token.FileSet, fn *ast.FuncDecl) string {
	name := fn.Name.Name
	if fn.Recv != nil && len(fn.Recv.List) > 0 {
		var receiver bytes.Buffer
		_ = format.Node(&receiver, set, fn.Recv.List[0].Type)
		name = receiver.String() + "." + name
	}
	return filepath.ToSlash(path) + "#" + name
}

func readLimits(path string) (map[string]int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var limits map[string]int
	if err = json.Unmarshal(data, &limits); err != nil {
		return nil, err
	}
	for id, n := range limits {
		if !strings.HasPrefix(id, "x/") || n < decisionLimit {
			return nil, fmt.Errorf("invalid extension limit %q: %d", id, n)
		}
	}
	return limits, nil
}

func checkComplexity(rows []finding, diagnostics io.Writer, limits map[string]int) error {
	count := 0
	seen := make(map[string]bool)
	for _, row := range rows {
		if row.Kind != "branch_count" {
			continue
		}
		limit := decisionLimit - 1
		if n, ok := limits[row.ID]; ok && !seen[row.ID] {
			limit = n
			seen[row.ID] = true
		}
		if row.Decisions == limit {
			continue
		}
		count++
		if _, err := fmt.Fprintf(diagnostics, "%s: %s has %d decisions (maximum %d)\n", row.Location, row.Function, row.Decisions, limit); err != nil {
			return err
		}
	}
	for id := range limits {
		if !seen[id] {
			return fmt.Errorf("remove obsolete extension limit for %s", id)
		}
	}
	if count > 0 {
		return fmt.Errorf("%d complexity changes: split new or growing functions and lower improved limits", count)
	}
	return nil
}

// Only mark direct inline synctest callbacks. Calls in shared helpers need review.
func virtualSleeps(file *ast.File) map[token.Pos]bool {
	var name string
	for _, imp := range file.Imports {
		if imp.Path.Value == `"testing/synctest"` {
			name = "synctest"
			if imp.Name != nil {
				name = imp.Name.Name
			}
		}
	}
	if name == "" {
		return nil
	}
	virtual := make(map[token.Pos]bool)
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Test" {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		body, inline := call.Args[1].(*ast.FuncLit)
		if !ok || id.Name != name || !inline {
			return true
		}
		ast.Inspect(body.Body, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				virtual[c.Pos()] = true
			}
			return true
		})
		return false
	})
	return virtual
}

func checkWaits(rows []finding, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var limits map[string]int
	if err := json.Unmarshal(data, &limits); err != nil {
		return err
	}
	if limits == nil {
		return fmt.Errorf("expected wait limits object in %s", path)
	}
	for id, n := range limits {
		if !strings.HasPrefix(id, "x/") || n < 1 {
			return fmt.Errorf("invalid wait limit %q: %d", id, n)
		}
	}
	for _, r := range rows {
		if r.Kind != "test_sleep" || r.Clock != "review" || !strings.HasPrefix(r.ID, "x/") {
			continue
		}
		if limits[r.ID] <= 0 {
			return fmt.Errorf("%s: unexpected wait in %s, use explicit synchronization or testing/synctest", r.Location, r.ID)
		}
		limits[r.ID]--
	}
	for id, n := range limits {
		if n != 0 {
			return fmt.Errorf("update obsolete wait allowance for %s in %s", id, path)
		}
	}
	return nil
}
