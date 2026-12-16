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
	"strconv"
	"strings"
)

type SnapshotTransfer struct {
	configSHA               string
	Repository              string `json:"repository"`
	BackupID                string `json:"backup_id"`
	Rclone                  string `json:"rclone"`
	Config                  string `json:"config"`
	Remote                  string `json:"remote"`
	Backend                 string `json:"backend"`
	Prefix                  string `json:"prefix"`
	RemoteRetention         bool   `json:"remote_retention,omitempty"`
	BandwidthBytesPerSecond int64  `json:"bandwidth_bytes_per_second,omitempty"`
}

type SnapshotTransferReceipt struct {
	ID             string `json:"id"`
	ManifestSHA256 string `json:"manifest_sha256"`
	Bytes          int64  `json:"bytes"`
	Backend        string `json:"backend"`
	ResumedBytes   int64  `json:"resumed_bytes,omitempty"`
}

var errSnapshotTransfer = errors.New("cannot verify the encrypted snapshot transfer")
var errSnapshotOutputLimit = errors.New("encrypted snapshot command output exceeds its limit")

func loadTransfer(ctx context.Context, file string) (SnapshotTransfer, error) {
	return loadSnapshotTransfer(ctx, file, true, true)
}

func loadSnapshotTransfer(ctx context.Context, file string, requireRepository, requireBackup bool) (SnapshotTransfer, error) {
	var transfer SnapshotTransfer
	if err := DecodeFile(file, &transfer); err != nil {
		return transfer, err
	}
	if requireRepository && privateDirectory(transfer.Repository) != nil ||
		(requireBackup || transfer.BackupID != "") && !namePattern.MatchString(transfer.BackupID) ||
		!safeAbsolute(transfer.Rclone) || !namePattern.MatchString(transfer.Remote) || !transfer.validPrefix() ||
		transfer.BandwidthBytesPerSecond < 0 || transfer.BandwidthBytesPerSecond > 1<<40 {
		return SnapshotTransfer{}, errSnapshotTransfer
	}
	switch transfer.Backend {
	case "s3", "sftp", "webdav":
	default:
		return SnapshotTransfer{}, errSnapshotTransfer
	}
	fileConfig, err := readPrivate(transfer.Config, 64<<10)
	if err != nil {
		return SnapshotTransfer{}, err
	}
	transfer.configSHA = sum(fileConfig)
	config, err := transfer.smallOutput(ctx, 128<<10, "config", "dump")
	if ctx.Err() != nil {
		return SnapshotTransfer{}, ctx.Err()
	}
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
	flags := []string{"--config", t.Config, "--log-level", "ERROR", "--retries", "2"}
	if t.BandwidthBytesPerSecond != 0 {
		flags = append(flags, "--bwlimit", strconv.FormatInt(t.BandwidthBytesPerSecond, 10)+"B")
	}
	command := exec.CommandContext(ctx, t.Rclone, append(flags, args...)...)
	command.Env = []string{"LANG=C", "PATH=/usr/bin:/bin", "HOME=" + filepath.Dir(t.Config)}
	return command
}

func (t SnapshotTransfer) smallOutput(ctx context.Context, limit int64, args ...string) ([]byte, error) {
	return t.readOutput(ctx, limit, false, args...)
}

func stopSnapshotReader(cmd *exec.Cmd, stream io.Closer) error {
	if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		// 终止失败时先关闭读取端，避免子进程因管道写满而无法退出。
		return errors.Join(err, stream.Close())
	}
	return nil
}

func (t SnapshotTransfer) readOutput(ctx context.Context, limit int64, allowMissingDirectory bool, args ...string) ([]byte, error) {
	cmd := t.run(ctx, args...)
	body, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return nil, errSnapshotTransfer
	}
	value, readErr := io.ReadAll(io.LimitReader(body, limit+1))
	oversize := int64(len(value)) > limit
	var stopErr error
	if readErr != nil || oversize {
		stopErr = stopSnapshotReader(cmd, body)
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, errors.Join(ctx.Err(), stopErr)
	}
	if oversize {
		return nil, errors.Join(errSnapshotOutputLimit, stopErr)
	}
	if readErr != nil {
		return nil, errors.Join(errSnapshotTransfer, stopErr)
	}
	var exit *exec.ExitError
	if allowMissingDirectory && errors.As(waitErr, &exit) && exit.ExitCode() == 3 && len(value) == 0 {
		return nil, nil
	}
	if waitErr != nil {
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

func (t SnapshotTransfer) upload(ctx context.Context) (_ SnapshotTransferReceipt, retErr error) {
	repo, err := openSnapshotRepository(ctx, t.Repository)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	return t.uploadLocked(ctx)
}

func (t SnapshotTransfer) uploadLocked(ctx context.Context) (SnapshotTransferReceipt, error) {
	meta, data, err := openSnapshot(t.Repository, t.BackupID)
	if err != nil {
		return SnapshotTransferReceipt{}, err
	}
	verifyErr := verifySnapshot(ctx, data, meta)
	if err := errors.Join(verifyErr, data.Close()); err != nil {
		return SnapshotTransferReceipt{}, err
	}
	local := filepath.Join(t.Repository, t.BackupID)
	manifest, err := readPrivate(filepath.Join(local, "manifest.json"), 64<<10)
	var checked SnapshotManifest
	if err != nil || json.Unmarshal(manifest, &checked) != nil || checked != meta {
		return SnapshotTransferReceipt{}, errSnapshotTransfer
	}
	checksum := sum(manifest)
	if t.RemoteRetention {
		objects, err := t.listRemoteObjects(ctx, true)
		if err != nil {
			return SnapshotTransferReceipt{}, err
		}
		if objects[remoteSnapshotKey{id: t.BackupID, checksum: checksum}].retirement {
			return SnapshotTransferReceipt{}, errRemoteRetirementPending
		}
	}
	remotePayload := t.remotePath(checksum, "payload")
	// 已验证的远端载荷可直接复用，丢失清单发布响应不需要重复上传。
	if err := t.verifyRemote(ctx, remotePayload, meta); err != nil {
		if ctx.Err() != nil {
			return SnapshotTransferReceipt{}, ctx.Err()
		}
		if err := t.run(ctx, "--immutable", "copyto", filepath.Join(local, "payload"), remotePayload).Run(); err != nil {
			return SnapshotTransferReceipt{}, errSnapshotTransfer
		}
		if err := t.verifyRemote(ctx, remotePayload, meta); err != nil {
			return SnapshotTransferReceipt{}, err
		}
	}
	if err := t.run(ctx, "--immutable", "copyto", filepath.Join(local, "manifest.json"), t.remotePath(checksum, "manifest.json")).Run(); err != nil {
		return SnapshotTransferReceipt{}, errSnapshotTransfer
	}
	remote, err := t.smallOutput(ctx, 64<<10, "cat", t.remotePath(checksum, "manifest.json"))
	if err != nil || !bytes.Equal(remote, manifest) {
		return SnapshotTransferReceipt{}, errSnapshotTransfer
	}
	return SnapshotTransferReceipt{ID: meta.ID, ManifestSHA256: checksum, Bytes: meta.Bytes, Backend: t.Backend}, nil
}

func (t SnapshotTransfer) verifyRemote(ctx context.Context, remote string, meta SnapshotManifest) error {
	hash := sha256.New()
	bytesRead, err := t.streamSnapshot(ctx, remote, meta, 0, hash)
	if err != nil || bytesRead != meta.Bytes || hex.EncodeToString(hash.Sum(nil)) != meta.SHA256 {
		return errSnapshotTransfer
	}
	return nil
}

var errSnapshotRange = errors.New("remote snapshot returned unexpected data outside the requested range")

func (t SnapshotTransfer) streamSnapshot(ctx context.Context, remote string, meta SnapshotManifest, offset int64, dst io.Writer) (int64, error) {
	remaining := meta.Bytes - offset
	args := []string{"cat", remote}
	if offset > 0 {
		args = append(args, "--offset", strconv.FormatInt(offset, 10))
	}
	cmd := t.run(ctx, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return 0, errSnapshotTransfer
	}
	n, copyErr := io.Copy(dst, io.LimitReader(stdout, remaining))
	var rangeErr error
	if copyErr == nil && n == remaining {
		var extra [1]byte
		if _, err := io.ReadFull(stdout, extra[:]); err != io.EOF {
			rangeErr = errSnapshotRange
		}
	}
	var stopErr error
	if copyErr != nil || n != remaining || rangeErr != nil {
		stopErr = stopSnapshotReader(cmd, stdout)
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return n, errors.Join(ctx.Err(), stopErr)
	}
	if rangeErr != nil {
		return n, errors.Join(rangeErr, stopErr)
	}
	if waitErr != nil || copyErr != nil || n != remaining {
		return n, errors.Join(errSnapshotTransfer, stopErr)
	}
	return n, nil
}
