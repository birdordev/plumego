//go:build linux || darwin

package delivery

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type quarantineFixture struct {
	config, site, vault, review string
}

func newQuarantineFixture(t *testing.T) quarantineFixture {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	fixture := quarantineFixture{config: filepath.Join(root, "integrity.json"), site: filepath.Join(root, "site"),
		vault: filepath.Join(root, "vault"), review: filepath.Join(root, "review")}
	for _, dir := range []string{fixture.site, filepath.Join(fixture.site, "public"), fixture.vault, fixture.review} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	data, err := json.Marshal(IntegrityProfile{Root: fixture.site, Baseline: filepath.Join(root, "baseline.json"),
		Directories: []string{"public"}})
	if err != nil {
		t.Fatal(err)
	}
	quarantineFixtureFile(t, fixture.config, data, 0600)
	return fixture
}

func quarantineFixtureFile(t *testing.T, path string, content []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, content, mode); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrityQuarantineRoundTrip(t *testing.T) {
	t.Parallel()
	f := newQuarantineFixture(t)
	ctx := t.Context()
	const path, id = "public/suspect.bin", "incident-001"
	content := []byte("known review artifact")
	digest := sum(content)
	source := filepath.Join(f.site, path)
	quarantineFixtureFile(t, source, content, 0700)
	if _, err := QuarantineSiteFile(ctx, f.config, f.vault, id, path, sum([]byte("different"))); err == nil {
		t.Fatal("mismatched digest authorized isolation")
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatal(err)
	}
	receipt, err := QuarantineSiteFile(ctx, f.config, f.vault, id, path, digest)
	if err != nil || receipt.State != "isolated" || receipt.Mode != 0700 || receipt.Bytes != int64(len(content)) || receipt.SHA256 != digest {
		t.Fatalf("unexpected quarantine receipt: %+v, %v", receipt, err)
	}
	if _, err := os.Lstat(source); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source remains published: %v", err)
	}
	assertPrivateQuarantineArtifact(t, filepath.Join(f.vault, id+".payload"), content)
	observed, err := ReadSiteQuarantine(ctx, f.config, f.vault, id)
	if err != nil || observed != receipt {
		t.Fatalf("readback receipt: %+v, %v", observed, err)
	}
	retry, err := QuarantineSiteFile(ctx, f.config, f.vault, id, path, digest)
	if err != nil || retry != receipt {
		t.Fatalf("retry changed quarantine: %+v, %v", retry, err)
	}
	if _, err := ExportSiteQuarantine(ctx, f.config, f.vault, id, filepath.Join(f.site, "public")); err == nil {
		t.Fatal("export to the served tree succeeded")
	}
	if _, err := ExportSiteQuarantine(ctx, f.config, f.vault, id, f.vault); err == nil {
		t.Fatal("export to the quarantine store succeeded")
	}
	export, err := ExportSiteQuarantine(ctx, f.config, f.vault, id, f.review)
	if err != nil || export.State != "exported" {
		t.Fatalf("inspection export: %+v, %v", export, err)
	}
	assertPrivateQuarantineArtifact(t, filepath.Join(f.review, id+".payload"), content)
	if _, err := ExportSiteQuarantine(ctx, f.config, f.vault, id, f.review); err != nil {
		t.Fatal(err)
	}
	quarantineFixtureFile(t, filepath.Join(f.review, id+".payload"), []byte("review kept"), 0600)
	if _, err := ExportSiteQuarantine(ctx, f.config, f.vault, id, f.review); err == nil {
		t.Fatal("export overwrote a different review file")
	}
	assertPrivateQuarantineArtifact(t, filepath.Join(f.review, id+".payload"), []byte("review kept"))
	quarantineFixtureFile(t, source, []byte("replacement"), 0600)
	state, err := QuarantineSiteFile(ctx, f.config, f.vault, id, path, digest)
	if err == nil || state.State != "source_present" {
		t.Fatalf("old receipt treated replacement as isolated: %+v, %v", state, err)
	}
	assertPrivateQuarantineArtifact(t, source, []byte("replacement"))
	quarantineFixtureFile(t, filepath.Join(f.vault, id+".payload"), []byte("changed vault artifact"), 0600)
	state, err = ReadSiteQuarantine(ctx, f.config, f.vault, id)
	if err == nil || state.State != "unverified" {
		t.Fatalf("tampered payload passed isolation verification: %+v, %v", state, err)
	}
	if _, err := ExportSiteQuarantine(ctx, f.config, f.vault, id, f.review); err == nil {
		t.Fatal("tampered vault artifact was exported")
	}
	if err := os.Remove(filepath.Join(f.vault, id+".payload")); err != nil {
		t.Fatal(err)
	}
	quarantineFixtureFile(t, source, content, 0600)
	state, err = QuarantineSiteFile(ctx, f.config, f.vault, id, path, digest)
	if err == nil || state.State != "unverified" {
		t.Fatalf("sealed id was reused after artifact loss: %+v, %v", state, err)
	}
	assertPrivateQuarantineArtifact(t, source, content)
}

func TestIntegrityQuarantineRejectsPathAliases(t *testing.T) {
	t.Parallel()
	f := newQuarantineFixture(t)
	content := []byte("preserve this file")
	digest := sum(content)
	file := filepath.Join(f.site, "public/live")
	quarantineFixtureFile(t, file, content, 0600)
	if err := os.Link(file, filepath.Join(f.site, "public/alias")); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	quarantineFixtureFile(t, outside, content, 0600)
	if err := os.Symlink(outside, filepath.Join(f.site, "public/symlink")); err != nil {
		t.Fatal(err)
	}
	quarantineFixtureFile(t, filepath.Join(f.site, "unmonitored"), content, 0600)
	for _, path := range []string{"public/live", "public/symlink", "public/../unmonitored", "unmonitored"} {
		if _, err := QuarantineSiteFile(t.Context(), f.config, f.vault, "bad-path", path, digest); err == nil {
			t.Fatalf("unsafe target accepted: %s", path)
		}
	}
	assertPrivateQuarantineArtifact(t, file, content)
	assertPrivateQuarantineArtifact(t, outside, content)
	if entries, err := os.ReadDir(f.vault); err != nil || len(entries) != 0 {
		t.Fatalf("rejected operations generated a quarantine record: %v, %v", entries, err)
	}
}

func TestIntegrityQuarantineResumesUnsealedPayload(t *testing.T) {
	t.Parallel()
	f := newQuarantineFixture(t)
	ctx := t.Context()
	const path, id = "public/suspect", "interrupted"
	source := filepath.Join(f.site, path)
	content := []byte("partly processed")
	digest := sum(content)
	quarantineFixtureFile(t, source, content, 0700)
	q, err := openIntegrityQuarantine(ctx, f.config, f.vault)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedPreparedQuarantine(q, id, path, digest, source); err != nil {
		t.Fatal(err)
	}
	observed, err := ReadSiteQuarantine(ctx, f.config, f.vault, id)
	if err != nil || observed.State != "prepared" {
		t.Fatalf("prepared file observation: %+v, %v", observed, err)
	}
	target := filepath.Join(f.vault, id+".payload")
	if err := os.Rename(source, target); err != nil {
		t.Fatal(err)
	}
	observed, err = ReadSiteQuarantine(ctx, f.config, f.vault, id)
	if err != nil || observed.State != "staged" {
		t.Fatalf("unsealed file observation: %+v, %v", observed, err)
	}
	if _, err := ExportSiteQuarantine(ctx, f.config, f.vault, id, f.review); err == nil {
		t.Fatal("unsealed file was exported")
	}
	receipt, err := QuarantineSiteFile(ctx, f.config, f.vault, id, path, digest)
	if err != nil || receipt.State != "isolated" {
		t.Fatalf("resume failed: %+v, %v", receipt, err)
	}
	assertPrivateQuarantineArtifact(t, target, content)
}

func seedPreparedQuarantine(q *integrityQuarantine, id, path, digest, source string) (retErr error) {
	defer func() { retErr = errors.Join(retErr, q.close()) }()
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	identity, _ := workspaceRangeStat(info)
	return q.prepare(newQuarantineRecord(q.scope, id, path, digest, sum([]byte(identity)), info))
}

func assertPrivateQuarantineArtifact(t *testing.T, name string, want []byte) {
	t.Helper()
	body, err := os.ReadFile(name)
	if err != nil || string(body) != string(want) {
		t.Fatalf("unexpected artifact: %q, %v", body, err)
	}
	info, err := os.Lstat(name)
	if err != nil || info.Mode() != 0600 {
		t.Fatalf("artifact is not a mode-0600 regular file: %v, %v", info, err)
	}
}
