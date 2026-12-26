package diagnose

import (
	"errors"
	"go/version"
	"regexp"
	"strconv"
	"strings"
)

const (
	framework = "github.com/birdordev/plumego"
	legacy    = "github.com/spcent/plumego"
)

type module struct {
	path, goVersion, pin                     string
	goLine, pinLine, legacyLine, replaceLine int
}

// Extract only relevant directives. Preserve quoted spaces and slashes and omit replacement targets.
func fields(line string) ([]string, bool) {
	var out []string
	for {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "//") {
			return out, true
		}
		if line[0] == '"' || line[0] == '`' {
			q, err := strconv.QuotedPrefix(line)
			if err != nil {
				return nil, false
			}
			value, err := strconv.Unquote(q)
			if err != nil {
				return nil, false
			}
			out = append(out, value)
			line = line[len(q):]
			continue
		}
		n := strings.IndexAny(line, " \t()")
		if i := strings.Index(line, "//"); i >= 0 && (n < 0 || i < n) {
			n = i
		}
		if n < 0 {
			n = len(line)
		}
		if n == 0 {
			n = 1
		}
		out = append(out, line[:n])
		line = line[n:]
	}
}

func parseModule(data []byte) (module, error) {
	var m module
	bad := errors.New("Cannot parse go.mod. Check the module declaration, versions, and directive blocks.")
	validVersion := regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+([-+][a-zA-Z0-9.+-]+)?$`)
	block := ""
	for i, line := range strings.Split(string(data), "\n") {
		f, ok := fields(line)
		if !ok {
			return m, bad
		}
		if len(f) == 0 {
			continue
		}
		op := block
		if block == "" {
			op, f = f[0], f[1:]
			if len(f) == 1 && f[0] == "(" {
				block = op
				continue
			}
		} else if len(f) == 1 && f[0] == ")" {
			block = ""
			continue
		}
		if !m.applyDirective(op, f, i+1, validVersion) {
			return m, bad
		}
	}
	if block != "" || m.path == "" {
		return m, bad
	}
	return m, nil
}

func (m *module) applyDirective(op string, f []string, line int, validVersion *regexp.Regexp) bool {
	switch op {
	case "module":
		if len(f) != 1 || m.path != "" || f[0] == "" {
			return false
		}
		m.path = f[0]
	case "go":
		if len(f) != 1 || m.goVersion != "" || !version.IsValid("go"+f[0]) {
			return false
		}
		m.goVersion, m.goLine = f[0], line
	case "require":
		return m.require(f, line, validVersion)
	case "replace":
		if !validReplacement(f) {
			return false
		}
		if f[0] == legacy || f[0] == framework {
			m.replaceLine = line
		}
	case "toolchain", "exclude", "retract", "tool", "godebug", "ignore":
	default:
		return false
	}
	return true
}

func validReplacement(fields []string) bool {
	switch len(fields) {
	case 3:
		return fields[1] == "=>"
	case 4:
		return fields[1] == "=>" || fields[2] == "=>"
	case 5:
		return fields[2] == "=>"
	default:
		return false
	}
}

func (m *module) require(f []string, line int, validVersion *regexp.Regexp) bool {
	if len(f) != 2 {
		return false
	}
	switch f[0] {
	case legacy:
		m.legacyLine = line
	case framework:
		if m.pin != "" || !validVersion.MatchString(f[1]) {
			return false
		}
		m.pin, m.pinLine = f[1], line
	}

	return true
}
