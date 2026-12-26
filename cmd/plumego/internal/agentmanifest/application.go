package agentmanifest

import (
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const frameworkModule = "github.com/birdordev/plumego"

const ApplicationGate = "make gates"
const ApplicationFile = "plumego.app.yaml"

type Application struct {
	Files      []string
	Missing    []string
	Violations []string
}

func regular(root, name string) bool {
	if !filepath.IsLocal(name) {
		return false
	}
	info, err := os.Lstat(filepath.Join(root, name))
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	for parent := filepath.Dir(name); parent != "."; parent = filepath.Dir(parent) {
		st, err := os.Lstat(filepath.Join(root, parent))
		if err != nil || !st.IsDir() {
			return false
		}
	}
	return true
}

// ApplicationAt recognizes versioned manifests and legacy scaffolds without relaxing framework checks.
func ApplicationAt(root string) (*Application, error) {
	_, err := os.Lstat(filepath.Join(root, ApplicationFile))
	marked := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	hasModule := regular(root, "go.mod")
	var module string
	var requiresFramework bool
	if hasModule {
		data, err := os.ReadFile(filepath.Join(root, "go.mod"))
		if err != nil {
			return nil, err
		}
		module, requiresFramework = moduleIdentity(data)
	}
	application, err := isApplication(root, marked, module, requiresFramework)
	if err != nil || !application {
		return nil, err
	}
	if marked {
		if err := checkMarker(root); err != nil {
			return nil, err
		}
	}
	if hasModule && (module == "" || !requiresFramework) {
		return nil, errors.New("go.mod: missing Plumego dependency")
	}
	app := applicationFiles(root, marked)
	if module != "" {
		if err := app.checkDomain(root, module); err != nil {
			return nil, err
		}
	}
	return app, nil
}

func isApplication(root string, marked bool, module string, requiresFramework bool) (bool, error) {
	framework := module == frameworkModule || regular(root, "specs/repo.yaml") || regular(root, "core/module.yaml")
	legacy := requiresFramework && regular(root, "cmd/app/main.go") && regular(root, "internal/app/app.go")
	if framework && (marked || legacy) {
		return false, fmt.Errorf("conflicting framework and application markers in %s", root)
	}
	if !marked && !legacy {
		if !framework && (regular(root, "go.mod") || !regular(root, "specs/task-routing.yaml")) {
			return false, fmt.Errorf("unknown project layout in %s: expected a Plumego application or framework", root)
		}
		return false, nil
	}
	return true, nil
}

// Only a require directive establishes a framework dependency. Exclude and
// replace blocks can contain the same module and version on their own line.
func moduleIdentity(data []byte) (module string, requiresFramework bool) {
	block := ""
	for line := range strings.SplitSeq(string(data), "\n") {
		line, _, _ = strings.Cut(line, "//")
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if fields[0] == ")" {
			block = ""
			continue
		}
		op := block
		if op == "" {
			op, fields = fields[0], fields[1:]
			if len(fields) == 1 && fields[0] == "(" {
				block = op
				continue
			}
		}
		switch op {
		case "module":
			if len(fields) == 1 {
				module = strings.Trim(fields[0], "\"")
			}
		case "require":
			if len(fields) == 2 && strings.Trim(fields[0], "\"") == frameworkModule && strings.HasPrefix(fields[1], "v") {
				requiresFramework = true
			}
		}
	}
	return module, requiresFramework
}

func checkMarker(root string) error {
	if !regular(root, ApplicationFile) {
		return fmt.Errorf("expected regular %s", ApplicationFile)
	}
	file, err := os.Open(filepath.Join(root, ApplicationFile))
	if err != nil {
		return err
	}
	defer file.Close()
	return ValidateApplicationMarker(file)
}

func applicationFiles(root string, marked bool) *Application {
	app := &Application{}
	for _, file := range []string{"AGENTS.md", "go.mod", "cmd/app/main.go", "internal/app/app.go", "internal/app/routes.go", "internal/handler/api.go", "internal/handler/health.go", "internal/config/config.go", "Makefile"} {
		if regular(root, file) {
			app.Files = append(app.Files, file)
		} else {
			app.Missing = append(app.Missing, file)
		}
	}
	if marked && !regular(root, "internal/handler/health_test.go") {
		app.Missing = append(app.Missing, "internal/handler/health_test.go")
	}
	for _, file := range []string{"internal/domain/item/item.go", "internal/handler/items.go", "internal/resource/users.go", "internal/scenario/profile.go", "internal/handler/health_test.go", "plumego.spec.yaml"} {
		if regular(root, file) {
			app.Files = append(app.Files, file)
		}
	}

	return app
}

// Inspect imports without executing project commands.
func (a *Application) checkDomain(root, module string) error {
	domain := filepath.Join(root, "internal", "domain")
	if _, err := os.Lstat(domain); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return filepath.WalkDir(domain, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && (strings.HasPrefix(entry.Name(), ".") || entry.Name() == "vendor") {
			return filepath.SkipDir
		}
		if !entry.Type().IsRegular() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		if !SourcePath(root, name) {
			return fmt.Errorf("unsafe domain path: %s", name)
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return fmt.Errorf("parse imports in %s: %w", name, err)
		}
		for _, spec := range file.Imports {
			value, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if forbidden := DomainViolation(module, value); forbidden != "" {
				a.Violations = append(a.Violations, name+" imports "+forbidden)
			}
		}
		return nil
	})
}

// SourcePath accepts only regular Go source files inside the project.
func SourcePath(root, name string) bool {
	if !filepath.IsLocal(name) || filepath.ToSlash(filepath.Clean(name)) != name || !strings.HasSuffix(name, ".go") {
		return false
	}
	if !strings.HasPrefix(name, "internal/") && !strings.HasPrefix(name, "cmd/app/") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") || part == "vendor" || part == "node_modules" {
			return false
		}
	}
	return regular(root, name)
}

func (a *Application) Manifest(module string) (*Manifest, error) {
	if module != "app" && module != "." {
		return nil, fmt.Errorf("unknown application module %q: use app", module)
	}
	if len(a.Missing) > 0 {
		return nil, fmt.Errorf("missing or unsafe application files: %s", strings.Join(a.Missing, ", "))
	}
	if len(a.Violations) > 0 {
		return nil, fmt.Errorf("domain boundary: %s", strings.Join(a.Violations, ", "))
	}
	return &Manifest{
		Name:             "app",
		Path:             "app",
		Layer:            "application",
		Status:           "active",
		Summary:          "Explicit HTTP service",
		EntrypointReads:  a.Files,
		Responsibilities: []string{"Wire routes in internal/app/routes.go; keep transport logic in internal/handler."},
		AllowedImports:   []string{"handler -> domain", "app -> handler"},
		ForbiddenImports: []string{"domain -> handler", "domain -> app"},
		TestCommands:     []string{ApplicationGate},
		StopConditions:   []string{"Review authorization, schema and public API changes before implementation."},
		AgentHints:       []string{"Keep net/http handlers and explicit wiring. Use contract for responses.", "Inspect Makefile before running validation."},
	}, nil
}

type Recipe struct {
	Name, Intent string
	Steps        []string
}

func ApplicationRecipe(task string) (Recipe, error) {
	switch strings.ReplaceAll(task, "-", "_") {
	case "http_endpoint", "add_http_endpoint":
		return Recipe{"add-http-endpoint", "Add an HTTP endpoint", []string{"Define the domain operation and error cases.", "Implement a handler and register an explicit route.", "Test success, invalid input and cancellation. Update the API description."}}, nil
	case "http_endpoint_bugfix", "bugfix_triage", "fix_bug", "bugfix":
		return Recipe{"http-endpoint-bugfix", "Repair an HTTP endpoint", []string{"Reproduce with a failing request test.", "Fix the owning layer and preserve the response contract.", "Run the regression and application gates."}}, nil
	case "acceptance_tests", "add_acceptance_tests":
		return Recipe{"add-acceptance-tests", "Exercise the public HTTP contract", []string{"Use a real registered route.", "Assert status, response and resulting state.", "Check denied requests and repeated submissions."}}, nil
	default:
		return Recipe{}, fmt.Errorf("unknown application task %q: use http_endpoint, http_endpoint_bugfix or acceptance_tests", task)
	}
}

// DomainViolation shares domain boundaries between scaffold checks and project diagnostics.
func DomainViolation(module, value string) string {
	for _, forbidden := range []string{"internal/handler", "internal/app"} {
		prefix := module + "/" + forbidden
		if value == prefix || strings.HasPrefix(value, prefix+"/") {
			return forbidden
		}
	}
	return ""
}

// ValidateApplicationMarker checks the version and layout and rejects extra fields or documents.
func ValidateApplicationMarker(file io.Reader) error {
	var spec struct {
		Version int
		Layout  string
	}
	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)
	if decoder.Decode(&spec) != nil || spec.Version != 1 || spec.Layout != "standard-service" || decoder.Decode(new(any)) != io.EOF {
		return fmt.Errorf("invalid %s: expected version 1, layout standard-service", ApplicationFile)
	}
	return nil
}
