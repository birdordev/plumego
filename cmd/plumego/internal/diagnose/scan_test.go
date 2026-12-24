package diagnose

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	file := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestOrdinaryModule(t *testing.T) {
	root := t.TempDir()
	write(t, root, "go.mod", "module example.org/a\ngo 1.22\n")
	write(t, root, "internal/domain/item/item.go", `package item
import (
 _ "example.org/a/internal/application"
 _ "example.org/a/internal/handlers"
 _ "github.com/birdordev/plumego-extra"
)
`)
	write(t, root, "internal/domain/item/item_test.go", `package item_test
import _ "example.org/a/internal/app"`)
	for _, d := range []string{"vendor", "node_modules", "testdata", ".git", "_tmp", "sub"} {
		write(t, root, d+"/bad.go", "invalid")
	}
	write(t, root, "sub/go.mod", "module sub")
	write(t, root, "Makefile", "gates:\n\ttouch side-effect\n")
	t.Setenv("PATH", t.TempDir())
	r, err := Scan(root, "v1.0.0", nil)
	if err != nil || r.Project != "go" || r.Nested != 1 || r.Files != 1 || r.Tests != 1 || len(r.Findings) != 0 {
		t.Fatal(r, err)
	}
	if _, err := os.Stat(filepath.Join(root, "side-effect")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestFindingsAndRepair(t *testing.T) {
	root := t.TempDir()
	const target = "v0.2.1-0.20261218101109-d0e45e4c4022"
	const mod = `module "example.org/service"
go 1.23.1
require (
 github.com/spcent/plumego v0.0.0
 "github.com/birdordev/plumego" v1.0.0 // indirect
)
replace (
 github.com/birdordev/plumego v1.0.0 => "../secret location"
)`
	write(t, root, "go.mod", mod)
	write(t, root, "internal/domain/model.go", `package domain
//line /private/not-a-real-file.go:999
import (
 _ "example.org/service/internal/app/api"
 _ "net/http"
 _ "github.com/spcent/plumego/core"
 _ "example.org/service/adapter/sql"
)`)
	write(t, root, "model_test.go", "package test")
	rules := []string{"internal/domain=adapter"}
	r, err := Scan(root, target, rules)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"legacy_module": 4, "pin_drift": 5, "framework_replace": 8, "domain_wiring": 4, "domain_transport": 5, "legacy_import": 6, "team_boundary": 7, "go_baseline": 2}
	if r.Current != "v1.0.0" || r.Target != target || r.Project != "plumego" || len(r.Findings) != len(want) {
		t.Fatal(r)
	}
	for _, f := range r.Findings {
		if want[f.Code] != f.Line || f.Action == "" {
			t.Fatal(f)
		}
		delete(want, f.Code)
	}
	encoded, err := json.Marshal(r)
	if err != nil || strings.Contains(string(encoded), "secret") || strings.Contains(string(encoded), root) {
		t.Fatal("unexpected report data")
	}
	again, err := Scan(root, target, rules)
	if err != nil || !reflect.DeepEqual(r, again) {
		t.Fatal("unstable report")
	}
	b, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil || string(b) != mod {
		t.Fatal("module changed")
	}
	write(t, root, "go.mod", "module example.org/service\ngo 1.26.0\nrequire "+framework+" "+target)
	write(t, root, "internal/domain/model.go", "package domain")
	r, err = Scan(root, target, rules)
	if err != nil || len(r.Findings) > 0 {
		t.Fatal(r, err)
	}
}

func TestUnsafeOrInvalidInputs(t *testing.T) {
	root := t.TempDir()
	for _, mod := range []string{"", "module a\nrequire (", "module a\ngo invalid", "module a\nrequire " + framework + " private-data"} {
		write(t, root, "go.mod", mod)
		if _, err := Scan(root, "", nil); err == nil || strings.Contains(err.Error(), "private-data") {
			t.Fatal(err)
		}
	}
	write(t, root, "go.mod", "module a")
	for _, rule := range []string{"a", "../a=b", "a=/b", "a=b=c", "a=*"} {
		if _, err := Scan(root, "", []string{rule}); err == nil {
			t.Fatal(rule)
		}
	}
	write(t, root, "bad.go", "package a\nimport \"private-data")
	if _, err := Scan(root, "", nil); err == nil || strings.Contains(err.Error(), "private-data") {
		t.Fatal(err)
	}
	write(t, root, "bad.go", "package a")
	outside := t.TempDir()
	write(t, outside, "private.go", "package secret")
	if err := os.Symlink(filepath.Join(outside, "private.go"), filepath.Join(root, "link.go")); err != nil {
		t.Skip(err)
	}
	if _, err := Scan(root, "", nil); err == nil {
		t.Fatal("followed symlink")
	}
}

func TestEditMatchesOnlyPhysicalImportBytes(t *testing.T) {
	root := t.TempDir()
	write(t, root, "go.mod", "module local\ngo 1.26.0")
	source := "package p\r\n// Example " + legacy + "\r\nimport alias \"" + legacy + "/router\"\r\nconst note=\"" + legacy + "\""
	write(t, root, "api.go", source)
	report, err := Scan(root, "v1.0.0", nil)
	if err != nil || len(report.Findings) == 0 {
		t.Fatal(report, err)
	}
	f := report.Findings[0]
	if f.Code != "legacy_import" || f.Edit == nil || f.Line != 3 {
		t.Fatal(f)
	}
	edit := f.Edit
	patched := source[:edit.Offset] + edit.After + source[edit.Offset+len(edit.Before):]
	if patched != strings.Replace(source, legacy+"/router", framework+"/router", 1) {
		t.Fatal(patched)
	}
	write(t, root, "api.go", patched)
	report, err = Scan(root, "v1.0.0", nil)
	if err != nil || len(report.Findings) == 0 || report.Findings[0].Code != "missing_pin" {
		t.Fatal(report, err)
	}
}
