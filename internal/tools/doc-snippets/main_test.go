package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtensionDocumentationChecks(t *testing.T) {
	root := t.TempDir()
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "guide.md"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("[self](guide.md#heading) [external](https://example.org)\n```text\n[ignore](missing)\n```\n")
	if err := checkDocument(root, "guide.md", nil); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"removed.md", "/removed.md", "../removed.md"} {
		write("Title\n[old](" + path + ")")
		if err := checkDocument(root, "guide.md", nil); err == nil || !strings.Contains(err.Error(), "guide.md:2") {
			t.Fatalf("link %q: %v", path, err)
		}
	}
	write("```go\npackage main\n")
	if _, err := goBlocks(filepath.Join(root, "guide.md")); err == nil {
		t.Fatal("truncated example silently skipped")
	}
}

func TestRunnableSnippetDiscovery(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"x/sample", "docs/modules/x"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, doc := range docPaths {
		path := filepath.Join(root, doc)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	doc := "```go\npackage main\nimport \"fmt\"\nfunc main(){\nfmt.Println(42)\n// Output: 42\n}\n```\n"
	if err := os.WriteFile(filepath.Join(root, "x/sample/README.md"), []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	examples := make(map[string]string)
	n, err := writePackageMainSnippets(t.TempDir(), root, examples)
	if err != nil || n != 1 || len(examples) != 1 {
		t.Fatalf("discovered %d, %v: %v", n, examples, err)
	}
	for _, want := range examples {
		if want != "42" {
			t.Fatalf("output contract = %q", want)
		}
	}
}

func TestConstructorMustBelongToDocumentedFamily(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "x", "sample", "child")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for name, code := range map[string]string{"api.go": "func NewLive(){}\nfunc (v T) NewMethod(){}", "api_test.go": "func NewFixture(){}"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("package child\n"+code), 0600); err != nil {
			t.Fatal(err)
		}
	}
	names, err := extensionConstructors(root)
	if err != nil {
		t.Fatal(err)
	}
	const doc = "docs/modules/x/sample/README.md"
	if err := checkConstructors(doc, 1, "`NewLive()`", names); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"`NewRemoved`", "`NewFixture`", "`NewMethod`"} {
		if err := checkConstructors(doc, 1, ref, names); err == nil {
			t.Fatalf("invalid constructor %s accepted", ref)
		}
	}
	if err := checkConstructors("x/other/README.md", 1, "`NewLive`", names); err == nil {
		t.Fatal("wrong family accepted")
	}
}

func TestExampleOutputLimit(t *testing.T) {
	var out exampleOutput
	if _, err := out.Write(make([]byte, 64<<10)); err != nil {
		t.Fatal(err)
	}
	if n, err := out.Write([]byte("extra")); err == nil || n != 0 || out.buf.Len() != 64<<10 {
		t.Fatalf("output limit: n=%d err=%v", n, err)
	}
}
