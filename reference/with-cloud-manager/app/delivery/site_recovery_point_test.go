//go:build linux || darwin

package delivery

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type recoveryPointFixture struct {
	profile      SiteRecoveryProfile
	input        string
	filesProfile string
	source       string
	app          Application
	target       ComposeTarget
}

func prepareRecoveryPointFixture(t *testing.T) recoveryPointFixture {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	repository, bundles, site := filepath.Join(dir, "repository"), filepath.Join(dir, "bundles"), filepath.Join(dir, "site")
	for _, root := range []string{repository, bundles, site} {
		if err := os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
	}
	app, target := testApp(), testTarget()
	app.Template, app.Title = "web-postgres", ""
	app.Database = &Database{Image: "postgres@sha256:" + strings.Repeat("c", 64),
		Name: "site", User: "site", Credentials: "site-credentials"}
	bundle, err := PrepareCompose(app, target, bundles)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site, "index.html"), []byte("site release v1"), 0600); err != nil {
		t.Fatal(err)
	}
	filesProfile := filepath.Join(dir, "files.json")
	fixtureJSON(t, filesProfile, FilesBackupProfile{Name: app.Name, Root: site, Repository: repository, BackupID: "files-original"})
	window := time.Now()
	if _, err := BackupWebsiteFiles(t.Context(), filesProfile); err != nil {
		t.Fatal(err)
	}
	fixture := recoveryPointFixture{input: filepath.Join(dir, "recovery.json"), filesProfile: filesProfile, source: site,
		app: app, target: target, profile: SiteRecoveryProfile{ID: "before-upgrade", Repository: repository,
			Bundle: filepath.Join(filepath.Dir(bundle.Profile), "bundle.json"), FilesBackup: "files-original",
			DatabaseBackup: "database-original", WindowStart: window}}
	fixture.writeDatabase(t, fixture.profile.DatabaseBackup, "example fixture")
	fixture.profile.WindowEnd = time.Now()
	fixtureJSON(t, fixture.input, fixture.profile)
	return fixture
}

func (f recoveryPointFixture) writeDatabase(t *testing.T, id, payload string) {
	t.Helper()
	meta := SnapshotManifest{ID: id, Engine: "postgresql", EngineID: f.target.EngineID, Source: f.app.Name,
		Image: f.app.Database.Image, Database: f.app.Database.Name}
	if _, err := writeSnapshot(t.Context(), f.profile.Repository, meta, func(out io.Writer) error {
		_, err := io.WriteString(out, payload)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSiteRecoveryPointPinsBothSnapshotsUntilRetirement(t *testing.T) {
	fixture := prepareRecoveryPointFixture(t)
	repo := fixture.profile.Repository
	fixtureJSON(t, filepath.Join(repo, snapshotPolicyFile), SnapshotRepositoryPolicy{Version: 1, RetainDays: 1, RetainLast: 1})
	newFiles := filepath.Join(t.TempDir(), "new-files.json")
	fixtureJSON(t, newFiles, FilesBackupProfile{Name: fixture.app.Name, Root: fixture.source, Repository: repo, BackupID: "files-newer"})
	if _, err := BackupWebsiteFiles(t.Context(), newFiles); err != nil {
		t.Fatal(err)
	}
	fixture.writeDatabase(t, "database-newer", "later data")
	cutoff := time.Now().AddDate(0, 0, 7)
	before, err := PlanSnapshotRetention(t.Context(), repo, cutoff)
	if err != nil || len(before.Remove) != 2 {
		t.Fatalf("expected two old retention candidates: %+v %v", before, err)
	}
	recorded, err := RecordSiteRecoveryPoint(t.Context(), fixture.input)
	if err != nil || recorded.Point.Application.Name != fixture.app.Name {
		t.Fatalf("cannot bind config and snapshots: %+v %v", recorded, err)
	}
	replay, err := RecordSiteRecoveryPoint(t.Context(), fixture.input)
	if err != nil || replay.SHA256 != recorded.SHA256 {
		t.Fatalf("record replay changed the fingerprint: %+v %v", replay, err)
	}
	if _, err := ApplySnapshotRetention(t.Context(), repo, before.SHA256, cutoff); err == nil {
		t.Fatal("retention accepted a preview created before the recovery point")
	}
	pinned, err := PlanSnapshotRetention(t.Context(), repo, cutoff)
	if err != nil || len(pinned.Remove) != 0 || len(pinned.Protected) != 4 {
		t.Fatalf("one or both recovery artifacts were not protected: %+v %v", pinned, err)
	}
	if _, err := VerifySiteRecoveryPoint(t.Context(), repo, fixture.profile.ID, strings.Repeat("1", 64)); !errors.Is(err, errSiteRecoveryPoint) {
		t.Fatalf("mismatched recovery fingerprint accepted: %v", err)
	}
	if err := os.RemoveAll(filepath.Dir(fixture.profile.Bundle)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(fixture.source); err != nil {
		t.Fatal(err)
	}
	confirmed, err := VerifySiteRecoveryPoint(t.Context(), repo, fixture.profile.ID, recorded.SHA256)
	if err != nil || confirmed.Point.ComposeSHA256 != recorded.Point.ComposeSHA256 {
		t.Fatalf("verification depended on the original site host configuration: %+v %v", confirmed, err)
	}
	target := filepath.Join(filepath.Dir(fixture.source), "restored")
	if err := RestoreWebsiteFiles(t.Context(), fixture.filesProfile, target); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(target, "index.html")); err != nil || string(data) != "site release v1" {
		t.Fatalf("linked file snapshot was not restorable: %v", err)
	}
	for range 2 {
		if _, err := RetireSiteRecoveryPoint(t.Context(), repo, fixture.profile.ID, recorded.SHA256); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := VerifySiteRecoveryPoint(t.Context(), repo, fixture.profile.ID, recorded.SHA256); !errors.Is(err, errSiteRecoveryPoint) {
		t.Fatalf("retired recovery point verified as active: %v", err)
	}
	after, err := PlanSnapshotRetention(t.Context(), repo, cutoff)
	if err != nil || len(after.Remove) != 2 {
		t.Fatalf("retirement did not release the protected artifacts: %+v %v", after, err)
	}
}

func TestSiteRecoveryPointRejectsDriftAndInvalidWindow(t *testing.T) {
	fixture := prepareRecoveryPointFixture(t)
	outOfWindow := fixture.profile
	outOfWindow.WindowStart = outOfWindow.WindowEnd
	fixtureJSON(t, fixture.input, outOfWindow)
	if _, err := RecordSiteRecoveryPoint(t.Context(), fixture.input); !errors.Is(err, errSiteRecoveryPoint) {
		t.Fatalf("snapshot outside the declared window was accepted: %v", err)
	}
	fixtureJSON(t, fixture.input, fixture.profile)
	recorded, err := RecordSiteRecoveryPoint(t.Context(), fixture.input)
	if err != nil {
		t.Fatal(err)
	}
	repo := fixture.profile.Repository
	path := filepath.Join(repo, fixture.profile.DatabaseBackup, "payload")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[0] ^= 1
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifySiteRecoveryPoint(t.Context(), repo, fixture.profile.ID, recorded.SHA256); !errors.Is(err, errSiteRecoveryPoint) {
		t.Fatalf("recovery verification did not reject modified payload: %v", err)
	}
	fixtureJSON(t, filepath.Join(repo, snapshotPolicyFile), SnapshotRepositoryPolicy{Version: 1, RetainDays: 1, RetainLast: 1})
	plan, err := PlanSnapshotRetention(t.Context(), repo, time.Now().AddDate(0, 0, 7))
	if err != nil || !slices.Contains(plan.Unverified, fixture.profile.DatabaseBackup) || len(plan.Remove) != 0 {
		t.Fatalf("corruption was not reported or allowed the remaining recovery material to be removed: %+v %v", plan, err)
	}
}
