package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

var (
	docPaths = []string{
		"README.md",
		"README_CN.md",
		"docs/start/getting-started.md",
		"docs/start/getting-started_CN.md",
		"docs/reference/canonical-style-guide.md",
		"docs/modules/core/README.md",
		"docs/start/adoption-path.md",
		"docs/guides/migration/from-stdmux.md",
	}

	packageMainPattern = regexp.MustCompile(`(?m)^package\s+main(\s|$)`)
	sanitizePattern    = regexp.MustCompile(`[^A-Za-z0-9]+`)
)

func main() {
	archive := flag.Bool("archive", false, "build against an isolated module archive of HEAD")
	flag.Parse()
	if err := run(*archive); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(archive bool) error {
	root, err := os.Getwd()
	if err != nil {
		return err
	}

	if err := os.MkdirAll(".local", 0755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Join(root, ".local"), "plumego-doc-snippets.*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	if !archive {
		if err := writeModuleFile(tmp, root); err != nil {
			return err
		}
	}

	examples := make(map[string]string)
	count, err := writePackageMainSnippets(tmp, root, examples)
	if err != nil {
		return err
	}

	fragmentCount, err := writeGettingStartedFragments(tmp, root)
	if err != nil {
		return err
	}
	count += fragmentCount

	if count == 0 {
		return fmt.Errorf("no package-main Go documentation snippets found")
	}

	cmd := exec.Command("go", "build", "-o", filepath.Join(tmp, ".bin")+string(filepath.Separator), "./...")
	cmd.Env = append(os.Environ(), "GOWORK=off")
	cmd.Dir = tmp
	if archive {
		cmd = exec.Command("node", "internal/tools/doc-consumer.mjs", tmp)
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}

	for name, want := range examples {
		if err := runExample(tmp, name, want); err != nil {
			return err
		}
	}
	fmt.Printf("compiled %d Go documentation snippets, verified %d outputs\n", count, len(examples))
	return nil
}

func writeModuleFile(tmp string, root string) error {
	content := fmt.Sprintf(`module example.org/doc-consumer

go 1.26.0

require github.com/birdordev/plumego v0.0.0

replace github.com/birdordev/plumego => %s
`, strconv.Quote(root))
	return os.WriteFile(filepath.Join(tmp, "go.mod"), []byte(content), 0o644)
}

func runExample(tmp, name, want string) error {
	exe := filepath.Join(tmp, ".bin", name)
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	cmd.Dir = filepath.Join(tmp, name)
	cmd.Env = []string{"HOME=" + cmd.Dir, "TMPDIR=" + cmd.Dir}
	var output exampleOutput
	cmd.Stdout = &output
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		return fmt.Errorf("%s: %w", name, ctx.Err())
	}
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if strings.TrimSpace(output.buf.String()) != want {
		return fmt.Errorf("%s: unexpected example output, want %q", name, want)
	}
	return nil
}

// Bound captured stdout even when a broken example prints in a loop.
type exampleOutput struct{ buf bytes.Buffer }

func (o *exampleOutput) Write(p []byte) (int, error) {
	if len(p) > (64<<10)-o.buf.Len() {
		return 0, errors.New("example stdout exceeds 64 KiB")
	}
	return o.buf.Write(p)
}

var outputLine = regexp.MustCompile(`(?m)^\s*// Output: ([^\n]+)$`)

func writePackageMainSnippets(tmp string, root string, examples map[string]string) (int, error) {
	total := 0
	constructors, err := extensionConstructors(root)
	if err != nil {
		return 0, err
	}
	docs := append([]string(nil), docPaths...)
	for _, dir := range []string{"x", "docs/modules/x"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && filepath.Ext(path) == ".md" {
				rel, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				docs = append(docs, rel)
			}
			return nil
		})
		if err != nil {
			return 0, err
		}
	}
	for _, doc := range docs {
		if err := checkDocument(root, doc, constructors); err != nil {
			return 0, err
		}
		blocks, err := goBlocks(filepath.Join(root, doc))
		if err != nil {
			if os.IsNotExist(err) {
				return 0, fmt.Errorf("missing doc: %s", doc)
			}
			return 0, err
		}

		snippetIndex := 0
		id := fmt.Sprintf("snippet-%d-%s", total, sanitize(doc))
		for _, block := range blocks {
			if !isPackageMain(block) {
				continue
			}
			snippetIndex++
			total++

			name := fmt.Sprintf("%s-%d", id, snippetIndex)
			if m := outputLine.FindStringSubmatch(block); m != nil {
				examples[name] = strings.TrimSpace(m[1])
			}
			dir := filepath.Join(tmp, name)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return 0, err
			}
			if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(block), 0o644); err != nil {
				return 0, err
			}
		}
	}
	return total, nil
}

func writeGettingStartedFragments(tmp string, root string) (int, error) {
	blocks, err := goBlocks(filepath.Join(root, "docs/start/getting-started.md"))
	if err != nil {
		if os.IsNotExist(err) {
			return 0, fmt.Errorf("missing doc: docs/start/getting-started.md")
		}
		return 0, err
	}

	count := 0
	for _, block := range blocks {
		if strings.TrimSpace(block) == "" || isPackageMain(block) {
			continue
		}

		count++
		dir := filepath.Join(tmp, fmt.Sprintf("docs-getting-started-fragment-%d", count))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return 0, err
		}
		if err := os.WriteFile(filepath.Join(dir, "main.go"), wrappedFragment(block), 0o644); err != nil {
			return 0, err
		}
	}
	return count, nil
}

func goBlocks(path string) ([]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	var blocks []string
	var snippet bytes.Buffer
	inGo := false

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		marker := strings.TrimSpace(line)
		switch {
		case !inGo && marker == "```go":
			inGo = true
			snippet.Reset()
		case inGo && marker == "```":
			inGo = false
			blocks = append(blocks, snippet.String())
		case inGo:
			snippet.WriteString(line)
			snippet.WriteByte('\n')
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if inGo {
		return nil, fmt.Errorf("%s: unterminated Go fence", path)
	}
	return blocks, nil
}

func wrappedFragment(block string) []byte {
	var body strings.Builder
	for _, line := range strings.SplitAfter(block, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == `import "github.com/birdordev/plumego/router"` {
			continue
		}
		body.WriteString(line)
	}

	var out bytes.Buffer
	out.WriteString(`package main

import (
	"log"
	"net/http"

	"github.com/birdordev/plumego"
	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/router"
)

func main() {
	app := core.New(core.DefaultConfig(), core.AppDependencies{})
	_ = router.Param
	_ = plumego.Param
`)
	out.WriteString(body.String())
	out.WriteString("}\n")
	return out.Bytes()
}

func isPackageMain(block string) bool {
	return packageMainPattern.MatchString(block)
}

func sanitize(value string) string {
	value = sanitizePattern.ReplaceAllString(value, "-")
	value = strings.Trim(value, "-")
	if value == "" {
		return "snippet"
	}
	return value
}

var localLink = regexp.MustCompile(`\]\(([^\s)]+)\)`)

func checkDocument(root, doc string, constructors map[string]bool) error {
	data, err := os.ReadFile(filepath.Join(root, doc))
	if err != nil {
		return err
	}
	fenced := false
	for i, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		if err := checkConstructors(doc, i+1, line, constructors); err != nil {
			return err
		}
		for _, m := range localLink.FindAllStringSubmatch(line, -1) {
			target, err := url.Parse(m[1])
			if err != nil {
				return fmt.Errorf("%s:%d: %w", doc, i+1, err)
			}
			if target.IsAbs() || target.Host != "" || target.Path == "" {
				continue
			}
			rel := filepath.Join(filepath.Dir(doc), filepath.FromSlash(target.Path))
			if strings.HasPrefix(target.Path, "/") {
				rel = filepath.FromSlash(strings.TrimPrefix(target.Path, "/"))
			}
			if !filepath.IsLocal(rel) {
				return fmt.Errorf("%s:%d: path outside repository: %s", doc, i+1, m[1])
			}
			if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
				return fmt.Errorf("%s:%d: broken link %s: %w", doc, i+1, m[1], err)
			}
		}
	}
	return nil
}
