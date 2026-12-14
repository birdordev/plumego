//go:build linux || darwin

package delivery

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveEncryptedSnapshotCatalog(t *testing.T) {
	rclone := os.Getenv("PLUMEGO_SNAPSHOT_RCLONE")
	if !safeAbsolute(rclone) {
		t.Skip("set PLUMEGO_SNAPSHOT_RCLONE to an absolute rclone binary path")
	}
	for _, backend := range []string{"s3", "sftp", "webdav"} {
		t.Run(backend, func(t *testing.T) {
			testLiveEncryptedSnapshotCatalog(t, rclone, backend)
		})
	}
}

func testLiveEncryptedSnapshotCatalog(t *testing.T, rclone, backend string) {
	t.Helper()
	dir := t.TempDir()
	config := prepareRemoteCatalogServer(t, rclone, backend, dir)
	repository := privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1})
	const body = "site restore evidence"
	meta := SnapshotManifest{ID: "nightly", Engine: "website-files", Source: "site"}
	if _, err := writeSnapshot(t.Context(), repository, meta, func(out io.Writer) error {
		_, err := io.WriteString(out, body)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "transfer.json")
	transfer := SnapshotTransfer{Rclone: rclone, Config: config, Backend: backend, Remote: "encrypted", Prefix: "test-site"}
	writeRepositoryFixtureJSON(t, file, transfer)
	catalog, err := ListRemoteSnapshots(t.Context(), file)
	if err != nil || len(catalog.Entries) != 0 {
		t.Fatalf("new repository: %+v, %v", catalog, err)
	}
	transfer.Repository, transfer.BackupID = repository, meta.ID
	writeRepositoryFixtureJSON(t, file, transfer)
	receipt, err := TransferSnapshot(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	check := func(expected string) {
		t.Helper()
		catalog, err := ListRemoteSnapshots(t.Context(), file)
		if err != nil || catalog.Backend != backend || len(catalog.Entries) != 1 {
			t.Fatalf("remote catalog: %+v, %v", catalog, err)
		}
		entry := catalog.Entries[0]
		if entry.ID != receipt.ID || entry.Status != expected || entry.ManifestSHA256 != receipt.ManifestSHA256 ||
			entry.Bytes != receipt.Bytes || entry.CreatedAt == nil || entry.Engine != meta.Engine {
			t.Fatalf("catalog entry: %+v", entry)
		}
	}
	partial := transfer
	partial.BackupID = "incomplete"
	unpublished := partial.run(t.Context(), "rcat", partial.remotePath(receipt.ManifestSHA256, "payload"))
	unpublished.Stdin = strings.NewReader(body)
	if err := unpublished.Run(); err != nil {
		t.Fatal(err)
	}
	transfer.Repository = ""
	transfer.BackupID = ""
	writeRepositoryFixtureJSON(t, file, transfer)
	check("payload_listed")
	transfer.BackupID = receipt.ID
	writeRepositoryFixtureJSON(t, file, transfer)
	check("payload_listed")
	proof, err := VerifyRemoteSnapshot(t.Context(), file, receipt.ManifestSHA256)
	if err != nil || proof != receipt {
		t.Fatalf("verification proof: %+v, %v", proof, err)
	}
	transfer.Repository = privateRepositoryFixture(t, SnapshotRepositoryPolicy{Version: 1})
	writeRepositoryFixtureJSON(t, file, transfer)
	fetched, err := FetchSnapshot(t.Context(), file, receipt.ManifestSHA256)
	if err != nil || fetched != receipt {
		t.Fatalf("fetch: %+v, %v", fetched, err)
	}
	payload := transfer.remotePath(receipt.ManifestSHA256, "payload")
	replace := transfer.run(t.Context(), "rcat", payload)
	replace.Stdin = strings.NewReader(strings.Repeat("x", len(body)))
	if err := replace.Run(); err != nil {
		t.Fatal(err)
	}
	check("payload_listed")
	if _, err := VerifyRemoteSnapshot(t.Context(), file, receipt.ManifestSHA256); err == nil {
		t.Fatal("verification accepted a corrupted payload of the correct length")
	}
	if err := transfer.run(t.Context(), "deletefile", payload).Run(); err != nil {
		t.Fatal(err)
	}
	check("payload_missing")
	damagedManifest := transfer.run(t.Context(), "rcat", transfer.remotePath(receipt.ManifestSHA256, "manifest.json"))
	damagedManifest.Stdin = strings.NewReader("{}")
	if err := damagedManifest.Run(); err != nil {
		t.Fatal(err)
	}
	damaged, err := ListRemoteSnapshots(t.Context(), file)
	if err != nil || len(damaged.Entries) != 1 || damaged.Entries[0].Status != "manifest_unverified" {
		t.Fatalf("corrupt manifest was listed with unexpected status: %+v, %v", damaged, err)
	}
	if _, err := VerifyRemoteSnapshot(t.Context(), file, receipt.ManifestSHA256); err == nil {
		t.Fatal("verification accepted a corrupt manifest")
	}
}

func prepareRemoteCatalogServer(t *testing.T, rclone, backend, dir string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	config := filepath.Join(dir, "rclone.conf")
	store := filepath.Join(dir, "remote")
	if err := os.Mkdir(store, 0700); err != nil {
		t.Fatal(err)
	}
	args := []string{"serve", backend, store, "--addr", address, "--config", config}
	base := "base:"
	const secret = "snapshot-test-only"
	var definition string
	switch backend {
	case "s3":
		args = append(args, "--auth-key", "snapshot-test,"+secret)
		base += "warehouse"
		definition = fmt.Sprintf("type = s3\nprovider = Other\naccess_key_id = snapshot-test\nsecret_access_key = %s\nregion = us-east-1\nendpoint = http://%s\n", secret, address)
	case "sftp":
		args = append(args, "--user", "snapshot-test", "--pass", secret)
		key := filepath.Join(dir, "ssh_host")
		if err := exec.CommandContext(ctx, "ssh-keygen", "-q", "-t", "ed25519", "-f", key, "-N", "").Run(); err != nil {
			t.Fatal(err)
		}
		args = append(args, "--key", key)
		public, err := os.ReadFile(key + ".pub")
		if err != nil {
			t.Fatal(err)
		}
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			t.Fatal(err)
		}
		knownHosts := filepath.Join(dir, "known_hosts")
		if err := os.WriteFile(knownHosts, []byte(fmt.Sprintf("[%s]:%s %s", host, port, public)), 0600); err != nil {
			t.Fatal(err)
		}
		definition = fmt.Sprintf("type = sftp\nhost = %s\nport = %s\nuser = snapshot-test\npass = %s\nknown_hosts_file = %s\n",
			host, port, obscureSnapshotTestValue(t, rclone, secret), knownHosts)
	case "webdav":
		args = append(args, "--user", "snapshot-test", "--pass", secret)
		definition = fmt.Sprintf("type = webdav\nurl = http://%s/\nvendor = other\nuser = snapshot-test\npass = %s\n",
			address, obscureSnapshotTestValue(t, rclone, secret))
	}
	contents := "[base]\n" + definition + "\n[encrypted]\ntype = crypt\nremote = " + base +
		"\npassword = " + obscureSnapshotTestValue(t, rclone, "snapshot-encryption-test-only") + "\n"
	if err := os.WriteFile(config, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(ctx, rclone, args...)
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		if err := command.Wait(); err != nil && command.ProcessState.Exited() && !errors.Is(err, context.Canceled) {
			t.Errorf("remote server exited: %v", err)
		}
	})
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		connection, err := net.DialTimeout("tcp", address, 100*time.Millisecond)
		if err == nil {
			if err := connection.Close(); err != nil {
				t.Fatal(err)
			}
			return config
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("remote server did not start")
	return ""
}

func obscureSnapshotTestValue(t *testing.T, rclone, input string) string {
	t.Helper()
	output, err := exec.CommandContext(t.Context(), rclone, "obscure", input).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(output))
}
