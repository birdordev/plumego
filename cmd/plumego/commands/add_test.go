package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/birdordev/plumego/cmd/plumego/internal/executil"
	"github.com/birdordev/plumego/cmd/plumego/internal/output"
	"gopkg.in/yaml.v3"
)

func TestAddValidExtensionRunsGoGet(t *testing.T) {
	moduleDir := writeExtensionModule(t, extensionModuleOptions{})
	runner := &fakeAddRunner{moduleDir: moduleDir}
	code, stdout := runAddCommand(t, runner, []string{"github.com/acme/plumego-example", "--version", "v0.1.0"})

	if code != 0 {
		t.Fatalf("exit code = %d, want 0; output=%s", code, stdout)
	}
	if !runner.goGetRan {
		t.Fatal("expected go get to run")
	}
	if got, want := runner.commands, []string{
		"go env -json GOWORK GOMOD", "go mod edit -json",
		"go list -m -json github.com/acme/plumego-example@v0.1.0",
		"go mod download -json github.com/acme/plumego-example@v0.1.0",
		"go vet ./...",
		"go get github.com/acme/plumego-example@v0.1.0",
		"go list -m -json github.com/acme/plumego-example",
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %#v, want %#v", got, want)
	}
	if !strings.Contains(stdout, `"module_added": true`) || !strings.Contains(stdout, `"schema validation"`) {
		t.Fatalf("expected compliance report, got: %s", stdout)
	}
}

func TestAddMissingSchemaExitsBeforeGoGet(t *testing.T) {
	moduleDir := t.TempDir()
	runner := &fakeAddRunner{moduleDir: moduleDir}
	code, stdout := runAddCommand(t, runner, []string{"github.com/acme/plumego-example"})

	if code != 1 {
		t.Fatalf("exit code = %d, want 1; output=%s", code, stdout)
	}
	if runner.goGetRan {
		t.Fatal("go get ran before schema validation passed")
	}
	if !strings.Contains(stdout, "schema not found") {
		t.Fatalf("expected schema not found message, got: %s", stdout)
	}
}

func TestAddInvalidSchemaExitsBeforeGoGet(t *testing.T) {
	moduleDir := writeExtensionModule(t, extensionModuleOptions{omitName: true})
	runner := &fakeAddRunner{moduleDir: moduleDir}
	code, stdout := runAddCommand(t, runner, []string{"github.com/acme/plumego-example"})

	if code != 1 {
		t.Fatalf("exit code = %d, want 1; output=%s", code, stdout)
	}
	if runner.goGetRan {
		t.Fatal("go get ran before schema validation passed")
	}
	if !strings.Contains(stdout, "missing required field") || !strings.Contains(stdout, "name") {
		t.Fatalf("expected missing name message, got: %s", stdout)
	}
}

func TestAddForbiddenImportExitsBeforeGoGet(t *testing.T) {
	moduleDir := writeExtensionModule(t, extensionModuleOptions{forbiddenImport: true})
	runner := &fakeAddRunner{moduleDir: moduleDir}
	code, stdout := runAddCommand(t, runner, []string{"github.com/acme/plumego-example"})

	if code != 1 {
		t.Fatalf("exit code = %d, want 1; output=%s", code, stdout)
	}
	if runner.goGetRan {
		t.Fatal("go get ran before forbidden import scan passed")
	}
	if !strings.Contains(stdout, "forbidden import detected") || !strings.Contains(stdout, "github.com/birdordev/plumego/contract") {
		t.Fatalf("expected forbidden import message, got: %s", stdout)
	}
}

func TestAddGoListNetworkFailureExitsWithRetrySuggestion(t *testing.T) {
	runner := &fakeAddRunner{goListErr: errors.New("network unavailable")}
	code, stdout := runAddCommand(t, runner, []string{"github.com/acme/plumego-example"})

	if code != 1 {
		t.Fatalf("exit code = %d, want 1; output=%s", code, stdout)
	}
	if runner.goGetRan {
		t.Fatal("go get ran after go list failure")
	}
	if !strings.Contains(stdout, "retry after checking network access and GOPROXY") {
		t.Fatalf("expected retry suggestion, got: %s", stdout)
	}
}

type fakeAddRunner struct {
	override  map[string]string
	moduleDir string
	goListErr error
	commands  []string
	goGetRan  bool
	writeSum  bool
}

func (r *fakeAddRunner) Run(_ context.Context, opts executil.Options) (executil.Result, error) {
	command := opts.Name + " " + strings.Join(opts.Args, " ")
	r.commands = append(r.commands, command)
	if out, ok := r.override[command]; ok {
		return executil.Result{Stdout: out}, nil
	}
	if command == "go env -json GOWORK GOMOD" {
		meta, _ := json.Marshal(map[string]string{"GOWORK": "off", "GOMOD": filepath.Join(opts.Dir, "go.mod")})
		return executil.Result{Stdout: string(meta)}, nil
	}
	if command == "go mod edit -json" {
		return executil.Result{Stdout: `{"Module":{"Path":"example.com/app"}}`}, nil
	}
	switch {
	case hasArgsPrefix(opts.Args, []string{"list", "-m", "-json"}):
		if r.goListErr != nil {
			return executil.Result{Stderr: r.goListErr.Error()}, r.goListErr
		}
		payload, _ := json.Marshal(goListModule{Path: "github.com/acme/plumego-example", Version: "v0.1.0"})
		return executil.Result{Stdout: string(payload)}, nil
	case hasArgsPrefix(opts.Args, []string{"mod", "download", "-json"}):
		payload, _ := json.Marshal(goDownloadModule{Path: "github.com/acme/plumego-example", Version: "v0.1.0", Dir: r.moduleDir})
		return executil.Result{Stdout: string(payload)}, nil
	case reflect.DeepEqual(opts.Args, []string{"vet", "./..."}):
		return executil.Result{}, nil
	case len(opts.Args) == 2 && opts.Args[0] == "get":
		r.goGetRan = true
		if r.writeSum {
			return executil.Result{}, os.WriteFile(filepath.Join(opts.Dir, "go.sum"), []byte("fixture-local"), 0600)
		}
		return executil.Result{}, nil
	default:
		return executil.Result{}, errors.New("unexpected command: " + command)
	}
}

func hasArgsPrefix(args []string, prefix []string) bool {
	return len(args) >= len(prefix) && reflect.DeepEqual(args[:len(prefix)], prefix)
}

type extensionModuleOptions struct {
	omitName        bool
	forbiddenImport bool
}

func writeExtensionModule(t *testing.T, opts extensionModuleOptions) string {
	t.Helper()
	dir := t.TempDir()
	name := "name: example\n"
	if opts.omitName {
		name = ""
	}
	manifest := name + `module_path: github.com/acme/plumego-example
status: experimental
handler_shape: "func(http.ResponseWriter, *http.Request)"
test_commands:
  - go test ./...
forbidden_imports:
  - github.com/birdordev/plumego/core
  - github.com/birdordev/plumego/router
  - github.com/birdordev/plumego/contract
  - github.com/birdordev/plumego/middleware
  - github.com/birdordev/plumego/security
  - github.com/birdordev/plumego/store
  - github.com/birdordev/plumego/health
  - github.com/birdordev/plumego/log
  - github.com/birdordev/plumego/metrics
no_init_side_effects: true
no_globals: true
owner: platform
`
	if err := os.WriteFile(filepath.Join(dir, communityExtensionManifest), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	source := `package example

import "net/http"

func Handler(w http.ResponseWriter, r *http.Request) {}
`
	if opts.forbiddenImport {
		source = `package example

import (
	"net/http"
	"github.com/birdordev/plumego/contract"
)

func Handler(w http.ResponseWriter, r *http.Request) {
	_ = contract.ContentTypeJSON
}
`
	}
	if err := os.WriteFile(filepath.Join(dir, "handler.go"), []byte(source), 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}
	return dir
}

func runAddCommand(t *testing.T, runner *fakeAddRunner, args []string) (int, string) {
	t.Helper()
	projectDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectDir, "go.mod"), []byte("module example.com/app\n\ngo 1.26.0\n"), 0o644); err != nil {
		t.Fatalf("write project go.mod: %v", err)
	}
	prev, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(projectDir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(prev)
	})

	formatter := output.NewFormatter()
	formatter.SetFormat("json")
	var out bytes.Buffer
	var errOut bytes.Buffer
	formatter.SetWriters(&out, &errOut)
	ctx := &Context{Out: formatter}
	err = (&AddCmd{runner: runner}).Run(ctx, args)
	if err == nil {
		return 0, out.String()
	}
	if code, ok := output.ExitCode(err); ok {
		return code, out.String() + errOut.String()
	}
	return 1, out.String() + errOut.String()
}

func TestAddPinsResolvedVersion(t *testing.T) {
	for _, suffix := range [][]string{nil, {"--version", "latest"}} {
		r := &fakeAddRunner{moduleDir: writeExtensionModule(t, extensionModuleOptions{})}
		code, out := runAddCommand(t, r, append([]string{"github.com/acme/plumego-example"}, suffix...))
		if code != 0 || !strings.Contains(out, `"version": "v0.1.0"`) || !strings.Contains(strings.Join(r.commands, "\n"), "go get github.com/acme/plumego-example@v0.1.0") {
			t.Fatalf("commands %v: %s", r.commands, out)
		}
	}
}

func TestAddRejectsOverridesAndWrongIdentity(t *testing.T) {
	const path = "github.com/acme/plumego-example"
	const query = "go list -m -json " + path
	const download = "go mod download -json " + path + "@v0.1.0"
	for _, tc := range []struct {
		command, response string
		afterGet          bool
	}{
		{"go env -json GOWORK GOMOD", `{"GOWORK":"/tmp/go.work"}`, false},
		{"go env -json GOWORK GOMOD", `{"GOMOD":"/dev/null"}`, false},
		{"go mod edit -json", `{"Module":{"Path":"example.com/app"},"Replace":[{"Old":{"Path":"` + path + `"}}]}`, false},
		{query + "@latest", `{"Path":"` + path + `"}`, false},
		{query + "@latest", `{"Path":"other","Version":"v0.1.0"}`, false},
		{download, `{"Path":"` + path + `","Version":"v0.2.0","Dir":"."}`, false},
		{download, `{"Path":"other","Version":"v0.1.0","Dir":"."}`, false},
		{query, `{"Path":"` + path + `","Version":"v0.2.0"}`, true},
		{query, `{"Path":"` + path + `","Version":"v0.1.0","Replace":{}}`, true},
	} {
		r := &fakeAddRunner{moduleDir: writeExtensionModule(t, extensionModuleOptions{}), override: map[string]string{tc.command: tc.response}}
		code, out := runAddCommand(t, r, []string{path})
		if code != 1 || r.goGetRan != tc.afterGet || strings.Contains(out, `"module_added": true`) {
			t.Fatalf("%s: %v %s", tc.command, r.commands, out)
		}
		if tc.command == download && len(r.commands) != 4 {
			t.Fatalf("unexpected commands after mismatched download: %v", r.commands)
		}
	}
}

func TestAddReportsConsumerChangesOnMismatch(t *testing.T) {
	const module = "github.com/acme/plumego-example"
	r := &fakeAddRunner{
		moduleDir: writeExtensionModule(t, extensionModuleOptions{}),
		writeSum:  true,
		override:  map[string]string{"go list -m -json " + module: `{"Path":"github.com/acme/plumego-example","Version":"v0.2.0"}`},
	}
	code, out := runAddCommand(t, r, []string{module})
	if code != 1 || !strings.Contains(out, "go.mod unchanged, go.sum changed") || strings.Contains(out, "fixture-local") {
		t.Fatalf("unexpected installation diagnostic: %s", out)
	}
	if got, err := os.ReadFile("go.sum"); err != nil || string(got) != "fixture-local" {
		t.Fatal("consumer changes were lost")
	}
}

func TestAddImportLiterals(t *testing.T) {
	const path = "github.com/birdordev/plumego/core"
	for _, tc := range []struct {
		literal string
		count   int
		invalid bool
	}{
		{"\"" + path + "\"", 1, false}, {"`" + path + "`", 1, false}, {`"github.com/birdordev/plumego/\x63ore"`, 1, false},
		{"\"" + path + "extra\"", 0, false}, {"bad", 0, true},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte("package x\nimport "+tc.literal+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		violations, err := scanForbiddenImports(dir, []string{path})
		if (err != nil) != tc.invalid || len(violations) != tc.count {
			t.Errorf("%s: %v %v", tc.literal, violations, err)
		}
	}
}

func TestAddSharedManifestCases(t *testing.T) {
	data, err := os.ReadFile("../../../internal/checks/community-extension/testdata/manifests.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Field, Value string
		Valid              bool
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(writeExtensionModule(t, extensionModuleOptions{}), communityExtensionManifest)
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		var fields map[string]any
		if err := yaml.Unmarshal(original, &fields); err != nil {
			t.Fatal(err)
		}
		if tc.Field != "" {
			delete(fields, tc.Field)
			if tc.Value != "" {
				if err := yaml.Unmarshal([]byte(tc.Field+": "+tc.Value+"\n"), &fields); err != nil {
					t.Fatal(err)
				}
			}
		}
		raw, err := yaml.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, raw, 0600); err != nil {
			t.Fatal(err)
		}
		parsed, err := readCommunityManifest(file)
		if err != nil {
			t.Fatal(err)
		}
		violations := validateCommunityManifest(parsed, "github.com/acme/plumego-example")
		if (len(violations) == 0) != tc.Valid {
			t.Errorf("%s: %v", tc.Name, violations)
		}
	}
}
