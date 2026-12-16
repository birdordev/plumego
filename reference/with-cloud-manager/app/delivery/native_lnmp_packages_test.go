package delivery

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeLNMPPackagesRequirePinnedComponents(t *testing.T) {
	p := NativeLNMPPackages{PolicySHA256: strings.Repeat("a", 64), Packages: map[string]string{
		"nginx-core": "1.24.0-2ubuntu7.21", "php8.3-fpm": "8.3.6-0ubuntu0.24.04.14",
		"php8.3-mysql": "8.3.6-0ubuntu0.24.04.14", "mysql-server-8.0": "8.0.46-0ubuntu0.24.04.6",
	}}
	if !p.valid() {
		t.Fatal("a pinned LNMP package set was rejected")
	}
	p.Packages["php8.4-fpm"] = p.Packages["php8.3-fpm"]
	if p.valid() {
		t.Fatal("a PHP runtime without its matching MySQL extension was accepted")
	}
	p.Packages["php8.4-mysql"] = p.Packages["php8.4-fpm"]
	if !p.valid() {
		t.Fatal("parallel version package pairs were rejected")
	}
	p.Packages["php8.4-mysql"] += ".1"
	if p.valid() {
		t.Fatal("PHP runtime with a differently versioned MySQL extension was accepted")
	}
	p.Packages["php8.4-mysql"] = p.Packages["php8.4-fpm"]
	p.Packages["curl"] = "1.0"
	if p.valid() {
		t.Fatal("package plan included an unrelated requested package")
	}
}

func TestNativeLNMPDatabasePasswordFileRespectsPrivateText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "password")
	if err := writeBundleFile(path, []byte("quote'backslash\\supported\n")); err != nil {
		t.Fatal(err)
	}
	if got, err := readLNMPPassword(path); got != "quote'backslash\\supported" || err != nil {
		t.Fatal("valid password file was rejected")
	}
}
