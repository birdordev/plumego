package commands

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/birdordev/plumego/cmd/plumego/internal/scaffold"
)

func TestApplicationWorkflow(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sample")
	if _, err := scaffold.CreateProject(dir, "sample", "example.com/sample", "canonical", true); err != nil {
		t.Fatal(err)
	}
	check := func(success bool, expected string, args ...string) {
		t.Helper()
		argv := append([]string{"--format", "json"}, args...)
		out, stderr, err := runCLI(t, append(argv, "--dir", dir), "")
		if (err == nil) != success || !strings.Contains(out+stderr, expected) {
			t.Fatalf("%v: %v %s%s", args, err, out, stderr)
		}
	}
	check(true, "ready", "doctor")
	check(true, "application", "agents", "list-modules")
	check(true, "make gates", "agents", "explain", "--module", "app")
	check(true, "internal/domain/item/item.go", "agents", "route", "--task", "http_endpoint")
	check(true, "http-endpoint-bugfix", "agents", "bundle", "--module", "app", "--task", "http_endpoint_bugfix")
	check(true, "add-acceptance-tests", "agents", "bundle", "--module", "app", "--task", "acceptance_tests")
	check(false, "unknown application path", "agents", "route", "--path", "../.env")
	check(false, "unknown application task", "agents", "route", "--task", "invalid")
	if err := exec.Command("git", "-C", dir, "add", "go.mod").Run(); err != nil {
		t.Fatal(err)
	}
	check(true, "initial", "agents", "validate-diff", "--dry-run")
	check(true, "go.mod", "agents", "validate-diff", "--dry-run")
	check(true, "main.go", "agents", "validate-diff", "--dry-run")
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte("gates:\n\t@echo checked > evidence\n"), 0644); err != nil {
		t.Fatal(err)
	}
	check(true, "application", "agents", "validate-diff", "--dry-run")
	if _, err := os.Stat(filepath.Join(dir, "evidence")); !os.IsNotExist(err) {
		t.Fatal("dry run executed Makefile")
	}
	check(true, "passed", "agents", "verify", "--changed", "app")
	if _, err := os.Stat(filepath.Join(dir, "evidence")); err != nil {
		t.Fatal(err)
	}
	check(false, "collect changed files", "agents", "validate-diff", "--dry-run", "--base", "missing-ref")
	bad := filepath.Join(dir, "internal/domain/item/bad.go")
	if err := os.WriteFile(bad, []byte("package item\nimport _ \"example.com/sample/internal/handler\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	check(false, "bad.go imports internal/handler", "doctor")
	if err := os.Remove(bad); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "plumego.app.yaml")
	if err := os.WriteFile(marker, []byte("version: 999\n"), 0644); err != nil {
		t.Fatal(err)
	}
	check(false, "invalid plumego.app.yaml", "doctor")
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	check(true, "ready", "doctor")
	if err := os.Remove(filepath.Join(dir, "internal/app/routes.go")); err != nil {
		t.Fatal(err)
	}
	check(false, "internal/app/routes.go", "doctor")
	if err := os.Mkdir(filepath.Join(dir, "specs"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "specs/repo.yaml"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	check(false, "conflicting", "doctor")
}

func TestApplicationCreateFailureLeavesNoPartialTree(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sample")
	t.Setenv("PATH", t.TempDir())
	if _, err := createApplication(dir, "sample", "sample", "canonical", true, scaffold.ProjectOptions{}); err == nil {
		t.Fatal("git init should fail")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("partial destination: %v", err)
	}
}

func TestApplicationSourceRouting(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sample")
	if _, err := scaffold.CreateProject(dir, "sample", "example.com/sample", "canonical", true); err != nil {
		t.Fatal(err)
	}
	const source = "internal/orders/query.go"
	const test = "internal/orders/query_test.go"
	if err := os.MkdirAll(filepath.Join(dir, "internal/orders"), 0755); err != nil {
		t.Fatal(err)
	}
	write := func(name string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("package orders\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	check := func(name string, want ...string) {
		t.Helper()
		out, stderr, err := runCLI(t, []string{"--format", "json", "agents", "route", "--dir", dir, "--path", name}, "")
		if err != nil {
			t.Fatalf("%v %s", err, stderr)
		}
		var got struct {
			Data struct {
				Start []string `json:"start_with"`
			}
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.Data.Start, append(want, "AGENTS.md", "Makefile")) {
			t.Fatalf("unexpected reads: %v", got.Data.Start)
		}
	}
	write(source)
	check(source, source)
	write(test)
	check(source, source, test)
	check(test, test, source)
	if err := os.Remove(filepath.Join(dir, test)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "go.mod"), filepath.Join(dir, test)); err == nil {
		check(source, source)
	}
}
