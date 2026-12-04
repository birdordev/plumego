package kubernetes

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectedBearerTokenPinsEachClientAndChangesWatchBinding(t *testing.T) {
	tokens := make(chan string, 2)
	cfg := fixtureConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokens <- r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"kind":"Namespace","apiVersion":"v1","metadata":{"name":"anchor","uid":"anchor-fixture-uid"}}`))
	}))
	root := t.TempDir()
	cfg.Token, cfg.TokenFile = "", filepath.Join(root, "token")
	if err := os.Symlink("..data/token", cfg.TokenFile); err != nil {
		t.Fatal(err)
	}
	projectTokenVersion(t, root, "..initial", testToken)
	first, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer first.CloseIdleConnections()
	projectTokenVersion(t, root, "..updated", "fixture-rotated-reader-token")
	second, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer second.CloseIdleConnections()
	for _, client := range []*Client{first, second} {
		if err := client.checkIdentity(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if <-tokens != "Bearer "+testToken || <-tokens != "Bearer fixture-rotated-reader-token" {
		t.Fatal("a client used a token other than the one pinned at construction")
	}
	if first.ObservationBinding() == second.ObservationBinding() || first.config.IndependentBearerCredential(second.config) {
		t.Fatal("watch binding or credential source did not follow token rotation")
	}
	alias := filepath.Join(root, "other-link")
	if err := os.Symlink("..data/token", alias); err != nil {
		t.Fatal(err)
	}
	aliasConfig, err := cfg.WithBearerCredential("", alias, nil)
	if err != nil || second.config.IndependentBearerCredential(aliasConfig) {
		t.Fatal("a second link to the same credential was treated as independent")
	}
	if _, err := NewScaleClient(cfg, &ScaleWriterConfig{Config: aliasConfig, MaxReplicas: 2}); err == nil {
		t.Fatal("workload writer accepted the same credential under a different name")
	}
}

func TestBearerTokenFileRejectsInvalidSources(t *testing.T) {
	root := t.TempDir()
	cfg := fixtureConfig(t, http.NotFoundHandler())
	private := filepath.Join(root, "private")
	shared := filepath.Join(root, "shared")
	oversize := filepath.Join(root, "oversize")
	multiline := filepath.Join(root, "multiline")
	outside := filepath.Join(t.TempDir(), "outside")
	escape := filepath.Join(root, "escape")
	for _, tc := range []struct {
		path, value string
		mode        os.FileMode
	}{
		{private, testToken, 0600},
		{shared, testToken, 0640},
		{oversize, strings.Repeat("x", maxBearerTokenBytes+3), 0600},
		{multiline, testToken + "\r\nsecond-line", 0600},
		{outside, testToken, 0600},
	} {
		if err := os.WriteFile(tc.path, []byte(tc.value), tc.mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, escape); err != nil {
		t.Fatal(err)
	}
	for _, input := range []Config{
		{Token: testToken, TokenFile: private}, {TokenFile: "relative"}, {TokenFile: root}, {TokenFile: shared},
		{TokenFile: oversize}, {TokenFile: multiline}, {TokenFile: escape}, {TokenFile: filepath.Join(root, "missing")},
	} {
		invalid := cfg
		invalid.Token, invalid.TokenFile = input.Token, input.TokenFile
		if _, err := NewClient(invalid); err == nil || strings.Contains(err.Error(), root) || strings.Contains(err.Error(), testToken) {
			t.Fatal("invalid source was accepted or disclosed in the error")
		}
	}
}

func projectTokenVersion(t *testing.T, root, version, token string) {
	t.Helper()
	if err := os.Mkdir(filepath.Join(root, version), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, version, "token"), []byte(token+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	next := filepath.Join(root, "..data-next")
	if err := os.Symlink(version, next); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, filepath.Join(root, "..data")); err != nil {
		t.Fatal(err)
	}
}
