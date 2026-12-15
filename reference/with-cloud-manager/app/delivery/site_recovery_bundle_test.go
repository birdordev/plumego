//go:build linux || darwin

package delivery

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSiteRecoveryBundleRestoresIdentityAndProtection(t *testing.T) {
	for _, native := range []bool{false, true} {
		name := "compose"
		if native {
			name = "native-lnmp"
		}
		t.Run(name, func(t *testing.T) {
			source, point := prepareRecoveryBundlePoint(t, native)
			bundle, err := ExportSiteRecoveryBundle(t.Context(), source, point.Point.ID, point.SHA256, "site-offsite")
			if err != nil || bundle.PointSHA256 != point.SHA256 {
				t.Fatalf("export: %+v %v", bundle, err)
			}
			dest := privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1})
			copyRecoveryBundleFixture(t, source, dest, bundle.BackupID)
			for range 2 {
				restored, err := ImportSiteRecoveryBundle(t.Context(), dest, bundle.BackupID, bundle.ManifestSHA256)
				if err != nil || restored.SHA256 != point.SHA256 || restored.Point.ID != point.Point.ID {
					t.Fatalf("import: %+v %v", restored, err)
				}
				if _, err := VerifySiteRecoveryPoint(t.Context(), dest, point.Point.ID, point.SHA256); err != nil {
					t.Fatal(err)
				}
			}
			repo, err := openRecoveryRepository(t.Context(), dest)
			if err != nil {
				t.Fatal(err)
			}
			pinned, err := repo.protectedRecoveryArtifacts(t.Context())
			if err := errors.Join(err, repo.closeChecked()); err != nil {
				t.Fatal(err)
			}
			if len(pinned) != len(point.Point.artifacts()) {
				t.Fatalf("expected every recovered artifact to be pinned: %v", pinned)
			}
			if _, err := RetireSiteRecoveryPoint(t.Context(), dest, point.Point.ID, point.SHA256); err != nil {
				t.Fatal(err)
			}
			if _, err := ImportSiteRecoveryBundle(t.Context(), dest, bundle.BackupID, bundle.ManifestSHA256); !errors.Is(err, errSnapshotExists) {
				t.Fatalf("import resurrected a retired point: %v", err)
			}
		})
	}
}

func TestSiteRecoveryBundleRejectsInvalidMembersAndQuota(t *testing.T) {
	ctx := t.Context()
	source, point := prepareRecoveryBundlePoint(t, false)
	bundle, err := ExportSiteRecoveryBundle(ctx, source, point.Point.ID, point.SHA256, "site-offsite")
	if err != nil {
		t.Fatal(err)
	}
	t.Run("quota then retry", func(t *testing.T) {
		dest := privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1, MaxSnapshots: 2})
		copyRecoveryBundleFixture(t, source, dest, bundle.BackupID)
		if _, err := ImportSiteRecoveryBundle(t.Context(), dest, bundle.BackupID, bundle.ManifestSHA256); !errors.Is(err, errSnapshotQuota) {
			t.Fatalf("import exceeded count quota: %v", err)
		}
		assertRecoveryBundleUnpublished(t, dest, point)
		fixtureJSON(t, filepath.Join(dest, snapshotPolicyFile), SnapshotRepositoryPolicy{Version: 1, MaxSnapshots: 3})
		if _, err := ImportSiteRecoveryBundle(t.Context(), dest, bundle.BackupID, bundle.ManifestSHA256); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("member changed under a valid outer digest", func(t *testing.T) {
		dest := privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1})
		doc, err := os.ReadFile(filepath.Join(source, bundle.BackupID, "manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		var meta SnapshotManifest
		if err := decodeSiteJSON(doc, &meta); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(source, bundle.BackupID, "payload"))
		if err != nil || !bytes.Contains(raw, []byte("example fixture")) {
			t.Fatalf("read fixture database: %v", err)
		}
		changed := bytes.Replace(raw, []byte("example fixture"), []byte("tampered sample"), 1)
		if _, err := writeSnapshot(t.Context(), dest, meta, func(out io.Writer) error {
			_, err := out.Write(changed)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		doc, err = os.ReadFile(filepath.Join(dest, bundle.BackupID, "manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ImportSiteRecoveryBundle(t.Context(), dest, bundle.BackupID, sum(doc)); !errors.Is(err, errSiteRecoveryBundle) {
			t.Fatalf("import accepted a changed database: %v", err)
		}
		assertRecoveryBundleUnpublished(t, dest, point)
	})
}

func assertRecoveryBundleUnpublished(t *testing.T, dest string, point SiteRecoveryReceipt) {
	t.Helper()
	if _, err := VerifySiteRecoveryPoint(t.Context(), dest, point.Point.ID, point.SHA256); err == nil {
		t.Fatal("incomplete point was registered")
	}
	usage, err := InspectSnapshotRepository(t.Context(), dest)
	if err != nil || usage.StagedBytes != 0 || usage.Snapshots != 1 {
		t.Fatalf("partial bundle left staged or published artifacts: %+v %v", usage, err)
	}
}

func copyRecoveryBundleFixture(t *testing.T, source, dest, id string) {
	t.Helper()
	if err := os.Mkdir(filepath.Join(dest, id), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"manifest.json", "payload"} {
		body, err := os.ReadFile(filepath.Join(source, id, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := writeBundleFile(filepath.Join(dest, id, name), body); err != nil {
			t.Fatal(err)
		}
	}
}

func prepareRecoveryBundlePoint(t *testing.T, native bool) (string, SiteRecoveryReceipt) {
	t.Helper()
	if !native {
		fixture := prepareRecoveryPointFixture(t)
		point, err := RecordSiteRecoveryPoint(t.Context(), fixture.input)
		if err != nil {
			t.Fatal(err)
		}
		return fixture.profile.Repository, point
	}

	source := privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1})
	digest := strings.Repeat("a", 64)
	start := time.Now().UTC()
	point := SiteRecoveryPoint{Version: 2, ID: "before-upgrade", SourcePort: 18080, WindowStart: start}
	point.Files = createRecoveryBundleFixtureArtifact(t, source, "files", "website-files", "", "")
	point.Database = createRecoveryBundleFixtureArtifact(t, source, "database", nativeLNMPMySQLEngine, "da596244-c588-4fc4-97d5-eb7cb786aa13", "fixture")
	point.NativeLNMP = &NativeLNMPRecoverySource{Name: "native-site", Version: "v1", HostSHA256: digest, ReleaseSHA256: digest,
		MySQLSHA256: digest, Configuration: createRecoveryBundleFixtureArtifact(t, source, "config", nativeLNMPConfigEngine, digest, "")}
	point.WindowEnd = time.Now().UTC()
	if !point.valid() {
		t.Fatal("invalid recovery fixture")
	}
	repo, err := openRecoveryRepository(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	recorded, err := repo.recordRecoveryPoint(t.Context(), point)
	if err := errors.Join(err, repo.closeChecked()); err != nil {
		t.Fatal(err)
	}
	return source, recorded
}

func createRecoveryBundleFixtureArtifact(t *testing.T, repository, id, engine, engineID, database string) RecoveryArtifact {
	t.Helper()
	meta, err := writeSnapshot(t.Context(), repository, SnapshotManifest{ID: id, Source: "native-site",
		Engine: engine, EngineID: engineID, Database: database}, func(out io.Writer) error {
		_, err := io.WriteString(out, id+" fixture")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(repository, id, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	return RecoveryArtifact{Manifest: meta, ManifestSHA256: sum(raw)}
}

func TestLiveEncryptedSiteRecoveryBundle(t *testing.T) {
	rclone := os.Getenv("PLUMEGO_SNAPSHOT_RCLONE")
	if !safeAbsolute(rclone) {
		t.Skip("set PLUMEGO_SNAPSHOT_RCLONE to an absolute rclone binary path")
	}
	for _, backend := range []string{"s3", "sftp", "webdav"} {
		t.Run(backend, func(t *testing.T) {
			dir := t.TempDir()
			config := prepareRemoteCatalogServer(t, rclone, backend, dir)
			for _, native := range []bool{false, true} {
				source, point := prepareRecoveryBundlePoint(t, native)
				testLiveSiteRecoveryBundle(t, t.Context(), SnapshotTransfer{
					Repository: source, BackupID: "offsite", Rclone: rclone, Config: config,
					Remote: "encrypted", Backend: backend, Prefix: point.Point.bundleSource(), RemoteRetention: true,
				}, point)
			}
		})
	}
}

func testLiveSiteRecoveryBundle(t *testing.T, ctx context.Context, transfer SnapshotTransfer, point SiteRecoveryReceipt) {
	t.Helper()
	bundle, err := ExportSiteRecoveryBundle(ctx, transfer.Repository, point.Point.ID, point.SHA256, transfer.BackupID)
	if err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(t.TempDir(), "transfer.json")
	fixtureJSON(t, profile, transfer)
	if _, err := TransferSnapshot(ctx, profile); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyRemoteSnapshot(ctx, profile, bundle.ManifestSHA256); err != nil {
		t.Fatal(err)
	}
	transfer.Repository = privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1})
	fixtureJSON(t, profile, transfer)
	if _, err := FetchSnapshot(ctx, profile, bundle.ManifestSHA256); err != nil {
		t.Fatal(err)
	}
	imported, err := ImportSiteRecoveryBundle(ctx, transfer.Repository, bundle.BackupID, bundle.ManifestSHA256)
	if err != nil || imported.SHA256 != point.SHA256 {
		t.Fatalf("restored recovery point identity: %+v %v", imported, err)
	}
	if _, err := VerifySiteRecoveryPoint(ctx, transfer.Repository, point.Point.ID, point.SHA256); err != nil {
		t.Fatal(err)
	}
}
