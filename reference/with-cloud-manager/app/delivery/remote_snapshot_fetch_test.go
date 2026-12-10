//go:build linux || darwin

package delivery

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSnapshotFetchResumptionProtectsPublication(t *testing.T) {
	const payload = "complete snapshot payload\n"
	const prefix = "complete"
	for _, tc := range []struct {
		name        string
		partial     string
		priorCommit bool
		ignoreRange bool
		wantErr     error
	}{
		{name: "range", partial: prefix},
		{name: "wrong prefix", partial: "corrupt!", wantErr: errFetchChecksum},
		{name: "ignored range", partial: prefix, ignoreRange: true, wantErr: errSnapshotRange},
		{name: "interrupted publish", partial: payload, priorCommit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1, MaxBytes: int64(len(payload)), MaxSnapshots: 1})
			fake := t.TempDir()
			config := filepath.Join(fake, "rclone.conf")
			binary := filepath.Join(fake, "rclone")
			profile := filepath.Join(fake, "profile.json")
			writeRepositoryFixtureJSON(t, config, struct{}{})
			manifest := filepath.Join(fake, "manifest.json")
			writeRepositoryFixtureJSON(t, manifest, SnapshotManifest{Version: 1, ID: "restore", Engine: "website-files",
				Source: "site", Bytes: int64(len(payload)), SHA256: sum([]byte(payload)), CreatedAt: time.Now().UTC()})
			body, err := os.ReadFile(manifest)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(fake, "payload"), []byte(payload), 0600); err != nil {
				t.Fatal(err)
			}
			const script = `#!/bin/sh
while [ "$#" -gt 0 ]; do
  case "$1" in
    --config|--log-level|--retries|--bwlimit) shift 2 ;;
    config) printf '%s\n' '{"encrypted":{"type":"crypt","remote":"base:"},"base":{"type":"webdav"}}'; exit ;;
    cat) break ;;
    *) exit 3 ;;
  esac
done
case "$2" in
  */manifest.json) cat "$HOME/manifest.json" ;;
  */payload)
    if [ "${3:-}" = "--offset" ] && [ ! -f "$HOME/ignore-range" ]; then
      dd if="$HOME/payload" bs=1 skip="$4" 2>/dev/null
    else
      cat "$HOME/payload"
    fi ;;
  *) exit 4 ;;
esac
`
			if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			if tc.ignoreRange {
				if err := os.WriteFile(filepath.Join(fake, "ignore-range"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			writeRepositoryFixtureJSON(t, profile, SnapshotTransfer{Repository: root, BackupID: "restore",
				Rclone: binary, Config: config, Remote: "encrypted", Backend: "webdav", Prefix: "site"})
			checksum := sum(body)
			stage := filepath.Join(root, fetchStageName("restore", checksum))
			if err := os.Mkdir(stage, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(stage, "payload"), []byte(tc.partial), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.priorCommit {
				if err := os.WriteFile(filepath.Join(stage, "manifest.json"), body, 0600); err != nil {
					t.Fatal(err)
				}
			}
			result, err := FetchSnapshot(t.Context(), profile, checksum)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("fetch error = %v, want %v", err, tc.wantErr)
				}
				if _, err := os.Lstat(filepath.Join(root, "restore")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("invalid snapshot became visible")
				}
				result, err = FetchSnapshot(t.Context(), profile, checksum)
			}
			wantResumed := int64(len(tc.partial))
			if tc.wantErr != nil {
				wantResumed = 0
			}
			if err != nil || result.ResumedBytes != wantResumed {
				t.Fatalf("fetch result = %+v, %v", result, err)
			}
			if err := DiscardSnapshotFetch(t.Context(), profile, checksum); err != nil {
				t.Fatal(err)
			}
			replay, err := FetchSnapshot(t.Context(), profile, checksum)
			if err != nil || replay.ManifestSHA256 != checksum || replay.ResumedBytes != 0 {
				t.Fatalf("published snapshot was not reusable: %+v, %v", replay, err)
			}
		})
	}
}
