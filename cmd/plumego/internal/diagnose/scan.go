// Package diagnose provides offline, read-only diagnostics for a single Go module.
package diagnose

import (
	"bytes"
	"errors"
	"go/parser"
	"go/token"
	"go/version"
	"io"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/birdordev/plumego/cmd/plumego/internal/agentmanifest"
)

type Edit struct {
	Offset int    `json:"offset" yaml:"offset"`
	Before string `json:"before" yaml:"before"`
	After  string `json:"after" yaml:"after"`
}

type Finding struct {
	Edit     *Edit  `json:"edit,omitempty" yaml:"edit,omitempty"`
	Code     string `json:"code" yaml:"code"`
	Severity string `json:"severity" yaml:"severity"`
	File     string `json:"file" yaml:"file"`
	Line     int    `json:"line" yaml:"line"`
	Action   string `json:"action" yaml:"action"`
}

type Report struct {
	Version  int        `json:"version" yaml:"version"`
	Project  string     `json:"project" yaml:"project"`
	Go       string     `json:"go" yaml:"go"`
	Current  string     `json:"current" yaml:"current"`
	Target   string     `json:"target" yaml:"target"`
	Files    int        `json:"files" yaml:"files"`
	Tests    int        `json:"tests" yaml:"tests"`
	Nested   int        `json:"nested_modules" yaml:"nested_modules"`
	Rules    []string   `json:"rules" yaml:"rules"`
	Findings []Finding  `json:"findings" yaml:"findings"`
	Verify   [][]string `json:"verify" yaml:"verify"`
}

func (r *Report) add(code, severity, file string, line int, action string) {
	r.Findings = append(r.Findings, Finding{Code: code, Severity: severity, File: file, Line: line, Action: action})
}

func read(root *os.Root, name string) ([]byte, error) {
	const maxSize = 8 << 20
	bad := errors.New("Diagnostic inputs must be readable regular files no larger than 8 MiB")
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSize {
		return nil, bad
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, bad
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil || len(b) > maxSize {
		return nil, bad
	}
	return b, nil
}

func under(name, prefix string) bool { return name == prefix || strings.HasPrefix(name, prefix+"/") }

func Scan(dir, target string, rules []string) (Report, error) {
	r := Report{
		Version: 1, Project: "go", Target: target,
		Rules: append([]string{}, rules...), Findings: []Finding{},
		Verify: [][]string{
			{"go", "build", "-mod=readonly", "./..."},
			{"go", "vet", "-mod=readonly", "./..."},
			{"go", "test", "-mod=readonly", "-race", "./..."},
		},
	}
	if err := validateRules(rules); err != nil {
		return r, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return r, errors.New("Cannot open the module directory")
	}
	defer root.Close()
	data, err := read(root, "go.mod")
	if err != nil {
		return r, errors.New("Specify a module root containing a regular go.mod file")
	}
	m, err := parseModule(data)
	if err != nil {
		return r, err
	}
	r.inspectModule(m)
	if err := r.inspectMarker(root, m); err != nil {
		return r, err
	}
	if err := r.walkSources(root, m); err != nil {
		return r, err
	}
	if r.Project == "plumego" && version.Compare("go"+m.goVersion, "go1.26.0") < 0 {
		r.add("go_baseline", "warning", "go.mod", max(1, m.goLine), "Verify Go 1.26.0 or later in the toolchain and CI images before upgrading.")
	}
	if r.Files == 0 {
		r.add("no_source", "warning", "go.mod", 1, "Check the module root and Go sources to scan.")
	} else if r.Tests == 0 {
		r.add("no_tests", "warning", "go.mod", 1, "Add success and failure tests for critical entry points before upgrading.")
	}
	return r, nil
}

func (r *Report) inspectImports(name string, data []byte, m module) error {
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, name, data, parser.ImportsOnly|parser.SkipObjectResolution)
	if err != nil {
		return errors.New("Cannot parse Go imports in " + name)
	}
	test := strings.HasSuffix(name, "_test.go")
	if test {
		r.Tests++
	} else {
		r.Files++
	}
	for _, imp := range file.Imports {
		value, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return errors.New("Invalid Go import path")
		}
		pos := set.PositionFor(imp.Path.Pos(), false)
		line := pos.Line
		if under(value, legacy) && !under(value, m.path) {
			r.Project = "plumego"
			r.add("legacy_import", "error", name, line, "Change the import prefix to "+framework+", preserve the package suffix, and check callers.")
			offset := pos.Offset + 1
			if bytes.HasPrefix(data[offset:], []byte(legacy)) {
				r.Findings[len(r.Findings)-1].Edit = &Edit{Offset: offset, Before: legacy, After: framework}
			}
		}
		if under(value, framework) && m.path != framework && !under(value, m.path) {
			r.Project = "plumego"
			if m.pin == "" {
				r.add("missing_pin", "error", name, line, "Declare and pin Plumego directly in go.mod.")
			}
		}
		if test {
			continue
		}
		r.inspectBoundary(name, value, line, m.path)
	}
	return nil
}

func validateRules(rules []string) error {
	for _, rule := range rules {
		from, to, ok := strings.Cut(rule, "=")
		if !ok || !fs.ValidPath(from) || !fs.ValidPath(to) || from == "." || to == "." || strings.ContainsAny(from+to, "=\\ \t\r\n*") {
			return errors.New("Specify two module directories, for example internal/service=internal/handler")
		}
	}

	return nil
}

func (r *Report) inspectModule(m module) {
	r.Go = m.goVersion
	r.Current = m.pin
	if m.path == framework {
		r.Project = "framework"
	} else if m.pin != "" || m.legacyLine != 0 || m.replaceLine != 0 {
		r.Project = "plumego"
	}
	if m.legacyLine != 0 {
		r.add("legacy_module", "error", "go.mod", m.legacyLine, "Migrate to "+framework+" and update imports and the pinned version.")
	}
	if m.replaceLine != 0 {
		r.add("framework_replace", "warning", "go.mod", m.replaceLine, "Remove the framework replacement in an isolated copy and verify the pinned version. Keep the original file for rollback.")
	}
	if m.pin != "" && m.pin != r.Target {
		r.add("pin_drift", "warning", "go.mod", m.pinLine, "Compare APIs and test both the current and CLI baseline versions before considering a downgrade.")
	}

}

func (r *Report) inspectMarker(root *os.Root, m module) error {
	if _, err := root.Lstat(agentmanifest.ApplicationFile); err == nil {
		if r.Project == "go" {
			r.Project = "plumego"
		}
		marker, err := read(root, agentmanifest.ApplicationFile)
		if err != nil {
			return err
		}
		if r.Project == "framework" || m.pin == "" || agentmanifest.ValidateApplicationMarker(bytes.NewReader(marker)) != nil {
			r.add("application_marker", "error", agentmanifest.ApplicationFile, 1, "Reconcile the application marker and module dependencies, then run plumego doctor.")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return errors.New("Cannot inspect the application marker")
	}

	return nil
}

func (r *Report) walkSources(root *os.Root, m module) error {
	return fs.WalkDir(root.FS(), ".", func(name string, e fs.DirEntry, err error) error {
		if err != nil {
			return errors.New("Cannot traverse the module directory")
		}
		if name == "." {
			return nil
		}
		if e.IsDir() {
			if strings.HasPrefix(e.Name(), ".") || strings.HasPrefix(e.Name(), "_") || e.Name() == "vendor" || e.Name() == "testdata" || e.Name() == "node_modules" {
				return fs.SkipDir
			}
			if _, err := root.Lstat(name + "/go.mod"); err == nil {
				r.Nested++
				return fs.SkipDir
			} else if !errors.Is(err, fs.ErrNotExist) {
				return errors.New("Cannot determine the nested module boundary")
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasPrefix(e.Name(), ".") || strings.HasPrefix(e.Name(), "_") {
			return nil
		}
		data, err := read(root, name)
		if err != nil {
			return err
		}
		return r.inspectImports(name, data, m)
	})
}

func (r *Report) inspectBoundary(name, value string, line int, modulePath string) {
	if under(name, "internal/domain") {
		if agentmanifest.DomainViolation(modulePath, value) != "" {
			r.add("domain_wiring", "error", name, line, "Move route and handler wiring to internal/app and inject dependencies through domain interfaces.")
		}
		if value == "net/http" || under(value, framework+"/contract") || under(value, framework+"/router") {
			r.add("domain_transport", "warning", name, line, "Move HTTP types and response conversion from the domain layer to handlers.")
		}
	}
	for _, rule := range r.Rules {
		from, to, _ := strings.Cut(rule, "=")
		if under(path.Dir(name), from) && under(value, modulePath+"/"+to) {
			r.add("team_boundary", "error", name, line, "Remove the direct dependency prohibited by "+rule+". Define an interface at the call site and wire it explicitly.")
		}
	}
}
