package commands

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdordev/plumego/cmd/plumego/internal/output"
	"github.com/birdordev/plumego/cmd/plumego/internal/scaffold"
)

func TestDiagnoseThresholds(t *testing.T) {
	root := t.TempDir()
	write := func(name, s string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module sample\ngo 1.26.0\nrequire github.com/birdordev/plumego "+scaffold.ReleaseVersion)
	write("main.go", "package main")
	run := func(code int, expected string, flags ...string) {
		t.Helper()
		out, stderr, err := runCLI(t, append([]string{"--format", "json", "agents", "diagnose", "--dir", root}, flags...), "")
		var exit *output.ExitError
		if (code == 0 && err != nil) || (code != 0 && (!errors.As(err, &exit) || exit.Code != code)) || !json.Valid([]byte(out)) || !strings.Contains(out, expected) {
			t.Fatalf("%v %s %s", err, out, stderr)
		}
	}
	run(0, "no_tests")
	run(0, "no_tests", "--fail-on", "error")
	run(2, "no_tests", "--fail-on", "warning")
	run(1, "Invalid arguments", "--fail-on", "typo")
	write("plumego.app.yaml", "version: 20")
	run(1, "application_marker", "--fail-on", "error")
	write("plumego.app.yaml", "version: 1\nlayout: standard-service")
	write("main_test.go", "package main")
	run(0, scaffold.ReleaseVersion, "--fail-on", "warning")
	if err := os.Mkdir(filepath.Join(root, "business"), 0700); err != nil {
		t.Fatal(err)
	}
	write("business/model.go", "package business\nimport _ \"sample/api\"")
	run(1, "team_boundary", "--fail-on", "error", "--deny-import", "storage=api", "--deny-import", "business=api")
}

func TestDiagnoseNewTemplates(t *testing.T) {
	for _, name := range newProjectTemplates {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "sample")
			if _, err := scaffold.CreateProject(dir, "sample", "example.org/sample", name, false, scaffold.ProjectOptions{PlumegoVersion: scaffold.ReleaseVersion}); err != nil {
				t.Fatal(err)
			}
			out, stderr, err := runCLI(t, []string{"--format", "json", "agents", "diagnose", "--dir", dir, "--fail-on", "warning"}, "")
			if err != nil || !strings.Contains(out, scaffold.ReleaseVersion) {
				t.Fatalf("%v %s %s", err, out, stderr)
			}
		})
	}
}
