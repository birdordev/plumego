package delivery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
)

type SnapshotTransfer struct {
	Repository string `json:"repository"`
	BackupID   string `json:"backup_id"`
	Rclone     string `json:"rclone"`
	Config     string `json:"config"`
	Remote     string `json:"remote"`
	Backend    string `json:"backend"`
	Prefix     string `json:"prefix"`
}

type SnapshotTransferReceipt struct {
	ID             string `json:"id"`
	ManifestSHA256 string `json:"manifest_sha256"`
	Bytes          int64  `json:"bytes"`
	Backend        string `json:"backend"`
}

var errSnapshotTransfer = errors.New("cannot verify the encrypted snapshot transfer")

func loadTransfer(ctx context.Context, file string) (SnapshotTransfer, error) {
	var transfer SnapshotTransfer
	if err := DecodeFile(file, &transfer); err != nil {
		return transfer, err
	}
	if privateDirectory(transfer.Repository) != nil || !namePattern.MatchString(transfer.BackupID) ||
		!safeAbsolute(transfer.Rclone) || !namePattern.MatchString(transfer.Remote) || !transfer.validPrefix() {
		return SnapshotTransfer{}, errSnapshotTransfer
	}
	switch transfer.Backend {
	case "s3", "sftp", "webdav":
	default:
		return SnapshotTransfer{}, errSnapshotTransfer
	}
	if _, err := readPrivate(transfer.Config, 64<<10); err != nil {
		return SnapshotTransfer{}, err
	}
	config, err := transfer.smallOutput(ctx, 128<<10, "config", "dump")
	var remotes map[string]map[string]string
	if err != nil || json.Unmarshal(config, &remotes) != nil {
		return SnapshotTransfer{}, errSnapshotTransfer
	}
	selected := remotes[transfer.Remote]
	base, _, ok := strings.Cut(selected["remote"], ":")
	if !ok || selected["type"] != "crypt" || !namePattern.MatchString(base) || remotes[base]["type"] != transfer.Backend {
		return SnapshotTransfer{}, errors.New("snapshot storage requires an encrypted remote of the configured backend")
	}
	return transfer, nil
}

func (t SnapshotTransfer) validPrefix() bool {
	if len(t.Prefix) > 180 {
		return false
	}
	for _, part := range strings.Split(t.Prefix, "/") {
		if !namePattern.MatchString(part) {
			return false
		}
	}
	return true
}

func (t SnapshotTransfer) run(ctx context.Context, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, t.Rclone, append([]string{"--config", t.Config, "--log-level", "ERROR", "--retries", "2"}, args...)...)
	command.Env = []string{"LANG=C", "PATH=/usr/bin:/bin", "HOME=" + filepath.Dir(t.Config)}
	return command
}

func (t SnapshotTransfer) smallOutput(ctx context.Context, limit int64, args ...string) ([]byte, error) {
	cmd := t.run(ctx, args...)
	body, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return nil, errSnapshotTransfer
	}
	value, readErr := io.ReadAll(io.LimitReader(body, limit+1))
	if readErr != nil || int64(len(value)) > limit {
		_ = cmd.Process.Kill()
	}
	if cmd.Wait() != nil || readErr != nil || int64(len(value)) > limit {
		return nil, errSnapshotTransfer
	}
	return value, nil
}

func (t SnapshotTransfer) remotePath(checksum, name string) string {
	return t.Remote + ":" + path.Join(t.Prefix, t.BackupID, checksum, name)
}

func TransferSnapshot(ctx context.Context, profile string) (SnapshotTransferReceipt, error) {
	t, err := loadTransfer(ctx, profile)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	return t.upload(ctx)
}

func (t SnapshotTransfer) upload(ctx context.Context) (SnapshotTransferReceipt, error) {
	repo, err := openSnapshotRepository(ctx, t.Repository)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	defer repo.close()
	return t.uploadLocked(ctx)
}

func (t SnapshotTransfer) uploadLocked(ctx context.Context) (SnapshotTransferReceipt, error) {
	meta, data, err := openSnapshot(t.Repository, t.BackupID)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	defer func() { _ = data.Close() }()
	if err := verifySnapshot(ctx, data, meta); err != nil {
		return SnapshotTransferReceipt{}, err
	}
	local := filepath.Join(t.Repository, t.BackupID)
	manifest, err := readPrivate(filepath.Join(local, "manifest.json"), 64<<10)
	var checked SnapshotManifest
	if err != nil || json.Unmarshal(manifest, &checked) != nil || checked != meta {
		return SnapshotTransferReceipt{}, errSnapshotTransfer
	}
	checksum := sum(manifest)
	for _, filename := range []string{"payload", "manifest.json"} {
		dst := t.remotePath(checksum, filename)
		if err := t.run(ctx, "--immutable", "copyto", filepath.Join(local, filename), dst).Run(); err != nil {
			return SnapshotTransferReceipt{}, errSnapshotTransfer
		}
		if filename == "payload" && t.verifyRemote(ctx, dst, meta) != nil {
			return SnapshotTransferReceipt{}, errSnapshotTransfer
		}
	}
	remote, err := t.smallOutput(ctx, 64<<10, "cat", t.remotePath(checksum, "manifest.json"))
	if err != nil || !bytes.Equal(remote, manifest) {
		return SnapshotTransferReceipt{}, errSnapshotTransfer
	}
	return SnapshotTransferReceipt{ID: meta.ID, ManifestSHA256: checksum, Bytes: meta.Bytes, Backend: t.Backend}, nil
}

func (t SnapshotTransfer) verifyRemote(ctx context.Context, remote string, meta SnapshotManifest) error {
	hash := sha256.New()
	bytesRead, err := t.streamSnapshot(ctx, remote, meta, hash)
	if err != nil || bytesRead != meta.Bytes || hex.EncodeToString(hash.Sum(nil)) != meta.SHA256 {
		return errSnapshotTransfer
	}
	return nil
}

func (t SnapshotTransfer) streamSnapshot(ctx context.Context, remote string, meta SnapshotManifest, dst io.Writer) (int64, error) {
	cmd := t.run(ctx, "cat", remote)
	stdout, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return 0, errSnapshotTransfer
	}
	n, copyErr := io.Copy(dst, io.LimitReader(stdout, meta.Bytes+1))
	if copyErr != nil || n != meta.Bytes {
		_ = cmd.Process.Kill()
	}
	if cmd.Wait() != nil || copyErr != nil || n != meta.Bytes {
		return n, errSnapshotTransfer
	}
	return n, nil
}

func FetchSnapshot(ctx context.Context, profile, checksum string) (SnapshotTransferReceipt, error) {
	if !hexDigestPattern.MatchString(checksum) {
		return SnapshotTransferReceipt{}, errSnapshotTransfer
	}
	t, err := loadTransfer(ctx, profile)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	manifest, err := t.smallOutput(ctx, 64<<10, "cat", t.remotePath(checksum, "manifest.json"))
	var meta SnapshotManifest
	if err != nil || sum(manifest) != checksum || json.Unmarshal(manifest, &meta) != nil || meta.ID != t.BackupID ||
		meta.Version != 1 || meta.Bytes <= 0 || meta.Bytes > maxSnapshotBytes || !hexDigestPattern.MatchString(meta.SHA256) || meta.CreatedAt.IsZero() {
		return SnapshotTransferReceipt{}, errSnapshotTransfer
	}
	repo, err := openSnapshotRepository(ctx, t.Repository)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	defer repo.close()
	limit, err := repo.reserve(ctx, t.BackupID, "")
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	if meta.Bytes > limit {
		return SnapshotTransferReceipt{}, errSnapshotQuota
	}
	stage, err := os.MkdirTemp(t.Repository, ".snapshot-fetch-")
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	file, err := os.OpenFile(filepath.Join(stage, "payload"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	hash := sha256.New()
	_, fetchErr := t.streamSnapshot(ctx, t.remotePath(checksum, "payload"), meta, io.MultiWriter(file, hash))
	if err := errors.Join(fetchErr, file.Sync(), file.Close()); err != nil {
		return SnapshotTransferReceipt{}, err
	}
	if hex.EncodeToString(hash.Sum(nil)) != meta.SHA256 {
		return SnapshotTransferReceipt{}, errSnapshotTransfer
	}
	if err := writeBundleFile(filepath.Join(stage, "manifest.json"), manifest); err != nil {
		return SnapshotTransferReceipt{}, err
	}
	if err := repo.publish(ctx, filepath.Base(stage), t.BackupID); err != nil {
		return SnapshotTransferReceipt{}, err
	}
	return SnapshotTransferReceipt{ID: meta.ID, ManifestSHA256: checksum, Bytes: meta.Bytes, Backend: t.Backend}, nil
}
