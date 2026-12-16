//go:build linux || darwin

package delivery

import (
	"archive/tar"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLiveEncryptedPVCFileFetch(t *testing.T) {
	rclone := os.Getenv("PLUMEGO_SNAPSHOT_RCLONE")
	if !safeAbsolute(rclone) {
		t.Skip("set PLUMEGO_SNAPSHOT_RCLONE to an absolute rclone binary path")
	}
	for _, backend := range []string{"s3", "sftp", "webdav"} {
		t.Run(backend, func(t *testing.T) {
			testEncryptedPVCFileFetch(t, rclone, backend)
		})
	}
}

func testEncryptedPVCFileFetch(t *testing.T, rclone, backend string) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	source := PVCFileClaim{ClusterUID: "source-cluster", Namespace: "apps", Claim: "vol", UID: "source-uid"}
	target := PVCFileClaim{ClusterUID: "recovery-cluster", Namespace: "apps", Claim: "vol", UID: "target-uid"}
	sourceRepo := privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1})
	targetRepo, err := filepath.EvalSymlinks(privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1}))
	if err != nil {
		t.Fatal(err)
	}
	profilePath, transferPath := filepath.Join(dir, "restore.json"), filepath.Join(dir, "transfer.json")
	const payload = "PVC recovery from a separate encrypted repository"
	snapshot, err := writeSnapshot(ctx, sourceRepo, SnapshotManifest{ID: "nightly-20261216", Engine: pvcFilesEngine,
		Source: "app-data", EngineID: source.ClusterUID, Database: source.binding()}, func(dst io.Writer) error {
		archive := tar.NewWriter(dst)
		if err := archive.WriteHeader(&tar.Header{Name: "sample.txt", Size: int64(len(payload)), Mode: 0600}); err != nil {
			return errors.Join(err, archive.Close())
		}
		_, err := io.WriteString(archive, payload)
		return errors.Join(err, archive.Close())
	})
	if err != nil {
		t.Fatal(err)
	}
	config := prepareRemoteCatalogServer(t, rclone, backend, dir)
	transfer := SnapshotTransfer{Repository: sourceRepo, BackupID: snapshot.ID, Rclone: rclone, Config: config,
		Backend: backend, Remote: "encrypted", Prefix: "pvc-backup"}
	writeRepositoryFixtureJSON(t, transferPath, transfer)
	upload, err := TransferSnapshot(ctx, transferPath)
	if err != nil {
		t.Fatal(err)
	}
	transfer.Repository = targetRepo
	writeRepositoryFixtureJSON(t, transferPath, transfer)
	profile := PVCFileProfile{Name: snapshot.Source, Source: source, Target: &target, BackupID: upload.ID,
		Mount: filepath.Join(dir, "absent-target-pvc"), Repository: targetRepo, NewDirectory: "restore", ManifestSHA: upload.ManifestSHA256}
	profile.Kubernetes.IdentityUID = target.ClusterUID
	wrongSource := profile
	wrongSource.Source.UID = "another-claim-uid"
	checkWrongSource := func() {
		t.Helper()
		writeRepositoryFixtureJSON(t, profilePath, wrongSource)
		if _, err := FetchPVCFileBackup(ctx, profilePath, transferPath); !errors.Is(err, errPVCFiles) {
			t.Fatalf("wrong source accepted: %v", err)
		}
	}
	checkWrongSource()
	for _, name := range []string{upload.ID, fetchStageName(upload.ID, upload.ManifestSHA256)} {
		if _, err := os.Lstat(filepath.Join(targetRepo, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("mismatched source wrote a snapshot or stage: %v", err)
		}
	}
	writeRepositoryFixtureJSON(t, profilePath, profile)
	fetched, err := FetchPVCFileBackup(ctx, profilePath, transferPath)
	if err != nil || fetched != upload {
		t.Fatalf("PVC fetch: %+v, %v", fetched, err)
	}
	checkWrongSource()
	writeRepositoryFixtureJSON(t, profilePath, profile)
	replayed, err := FetchPVCFileBackup(ctx, profilePath, transferPath)
	if err != nil || replayed != fetched {
		t.Fatalf("PVC fetch replay: %+v, %v", replayed, err)
	}
	if _, err := os.Lstat(profile.Mount); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("PVC fetch touched the target mount: %v", err)
	}
	destination := filepath.Join(dir, "archive-readback")
	if err := restoreFileSnapshot(ctx, targetRepo, snapshot.ID, destination, validPVCFilePath, func(meta SnapshotManifest) bool {
		return profile.checkSnapshotSource(meta) == nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(destination, "sample.txt"))
	if err != nil || string(body) != payload {
		t.Fatalf("archive readback differs: %q, %v", body, err)
	}
	wrongTransfer := transfer
	wrongTransfer.BackupID = "other-backup"
	writeRepositoryFixtureJSON(t, transferPath, wrongTransfer)
	if _, err := FetchPVCFileBackup(ctx, profilePath, transferPath); !errors.Is(err, errPVCFiles) {
		t.Fatalf("mismatched transfer ID accepted: %v", err)
	}
	writeRepositoryFixtureJSON(t, transferPath, transfer)
	if err := os.WriteFile(filepath.Join(targetRepo, snapshot.ID, "payload"), []byte(strings.Repeat("x", int(snapshot.Bytes))), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := FetchPVCFileBackup(ctx, profilePath, transferPath); err == nil {
		t.Fatal("replay accepted damaged local payload")
	}
}
