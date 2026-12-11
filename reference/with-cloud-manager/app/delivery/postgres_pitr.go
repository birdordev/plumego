package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var errPostgresPITR = errors.New("cannot prepare an isolated PostgreSQL recovery target")

type PostgresPITRProfile struct {
	BaseBackup   string    `json:"base_backup"`
	ManifestSHA  string    `json:"manifest_sha256"`
	WALArchive   string    `json:"wal_archive"`
	Destination  string    `json:"destination"`
	VerifyBackup string    `json:"pg_verifybackup"`
	RecoverUntil time.Time `json:"recover_until"`
	MaxBytes     int64     `json:"max_bytes"`
}

type PostgresPITRReceipt struct {
	State        string    `json:"state"`
	ManifestSHA  string    `json:"manifest_sha256"`
	Destination  string    `json:"destination"`
	RecoveryTime time.Time `json:"recovery_time"`
	DataBytes    int64     `json:"data_bytes"`
}

func PreparePostgresPITR(ctx context.Context, profile string) (PostgresPITRReceipt, error) {
	var p PostgresPITRProfile
	if err := DecodeFile(profile, &p); err != nil {
		return PostgresPITRReceipt{}, err
	}
	if err := p.validate(); err != nil {
		return PostgresPITRReceipt{}, err
	}
	p.RecoverUntil = p.RecoverUntil.UTC().Truncate(time.Microsecond)
	parent := filepath.Dir(p.Destination)
	root, lock, err := lockDeliveryDirectory(ctx, parent, errPostgresPITR)
	if err != nil {
		return PostgresPITRReceipt{}, err
	}
	defer func() { _ = errors.Join(lock.Close(), root.Close()) }()
	target := filepath.Base(p.Destination)
	if _, err := root.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		return PostgresPITRReceipt{}, errPostgresPITR
	}
	stage, err := os.MkdirTemp(parent, ".postgres-pitr-")
	if err != nil {
		return PostgresPITRReceipt{}, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	data := filepath.Join(stage, "data")
	for _, directory := range []string{data, filepath.Join(stage, "socket")} {
		if err := os.Mkdir(directory, 0700); err != nil {
			return PostgresPITRReceipt{}, err
		}
	}
	size, err := copyPostgresBase(ctx, p.BaseBackup, data, p.MaxBytes)
	if err != nil {
		return PostgresPITRReceipt{}, err
	}
	if err := p.verify(ctx, data); err != nil {
		return PostgresPITRReceipt{}, err
	}
	if err := p.isolate(data); err != nil {
		return PostgresPITRReceipt{}, err
	}
	receipt := PostgresPITRReceipt{State: "prepared", ManifestSHA: p.ManifestSHA, Destination: p.Destination,
		RecoveryTime: p.RecoverUntil, DataBytes: size}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return PostgresPITRReceipt{}, err
	}
	if err := os.WriteFile(filepath.Join(stage, "pitr-receipt.json"), raw, 0600); err != nil {
		return PostgresPITRReceipt{}, err
	}
	if err := syncPostgresStage(ctx, stage); err != nil {
		return PostgresPITRReceipt{}, err
	}
	if err := ctx.Err(); err != nil {
		return PostgresPITRReceipt{}, err
	}
	if _, err := root.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		return PostgresPITRReceipt{}, errPostgresPITR
	}
	if err := root.Rename(filepath.Base(stage), target); err != nil {
		return PostgresPITRReceipt{}, err
	}
	return receipt, syncWorkspaceFolder(root)
}

func syncPostgresStage(ctx context.Context, stage string) error {
	return filepath.WalkDir(stage, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() || entry.Name() == "pitr-receipt.json" || entry.Name() == "postgresql.conf" ||
			entry.Name() == "postgresql.auto.conf" || entry.Name() == "pg_hba.conf" || entry.Name() == "recovery.signal" {
			return syncDeliveryDirectory(path)
		}
		return nil
	})
}

func (p PostgresPITRProfile) validate() error {
	if !hexDigestPattern.MatchString(p.ManifestSHA) || p.RecoverUntil.IsZero() || p.RecoverUntil.After(time.Now()) ||
		p.MaxBytes <= 0 || p.MaxBytes > 1<<40 || !validUnitPath(p.VerifyBackup) || !validUnitPath(p.Destination) ||
		privateDirectory(filepath.Dir(p.Destination)) != nil || !validUnitPath(p.WALArchive) {
		return errPostgresPITR
	}
	parent := filepath.Dir(p.Destination)
	for _, dir := range []string{p.BaseBackup, p.WALArchive, parent} {
		if real, err := filepath.EvalSymlinks(dir); err != nil || real != dir || privateDirectory(dir) != nil {
			return errPostgresPITR
		}
	}
	if !disjointSnapshotLocations(p.BaseBackup, p.WALArchive) || !disjointSnapshotLocations(p.BaseBackup, p.Destination) ||
		!disjointSnapshotLocations(p.WALArchive, p.Destination) {
		return errPostgresPITR
	}
	return nil
}

func (p PostgresPITRProfile) verify(ctx context.Context, data string) error {
	raw, err := readPrivate(filepath.Join(data, "backup_manifest"), 64<<20)
	if err != nil || sum(raw) != p.ManifestSHA {
		return errPostgresPITR
	}
	if err := verifyPostgresArchiveIdentity(p.WALArchive, raw); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, p.VerifyBackup, "--exit-on-error", data)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
	if err := cmd.Run(); err != nil {
		return errors.New("PostgreSQL base backup integrity verification failed")
	}
	return nil
}

func (p PostgresPITRProfile) isolate(data string) error {
	settings := fmt.Sprintf(`listen_addresses = ''
unix_socket_directories = '%s/socket'
archive_mode = off
hot_standby = on
restore_command = '/bin/cp ''%s/%%f'' ''%%p'''
recovery_target_time = '%s'
recovery_target_timeline = 'current'
recovery_target_action = 'pause'
`, p.Destination, p.WALArchive, p.RecoverUntil.Format("2006-01-02 15:04:05.000000 -0700"))
	for _, file := range []struct{ name, value string }{
		{"postgresql.conf", settings}, {"postgresql.auto.conf", ""}, {"pg_hba.conf", "local all all peer\n"}, {"recovery.signal", ""},
	} {
		if err := os.WriteFile(filepath.Join(data, file.name), []byte(file.value), 0600); err != nil {
			return err
		}
	}
	return nil
}

func copyPostgresBase(ctx context.Context, source, destination string, limit int64) (int64, error) {
	in, err := os.OpenRoot(source)
	if err != nil {
		return 0, err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenRoot(destination)
	if err != nil {
		return 0, err
	}
	defer func() { _ = out.Close() }()
	var size int64
	err = fs.WalkDir(in.FS(), ".", func(path string, item fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if path == "." {
			return nil
		}
		if path == "postmaster.pid" || path == "standby.signal" || path == "recovery.signal" || strings.HasPrefix(path, "pg_tblspc/") {
			return errPostgresPITR
		}
		if item.IsDir() {
			return out.Mkdir(path, 0700)
		}
		info, err := item.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > limit-size {
			return errPostgresPITR
		}
		if err := copyPostgresBaseFile(ctx, in, out, path, info); err != nil {
			return err
		}
		size += info.Size()
		return nil
	})
	return size, err
}

func copyPostgresBaseFile(ctx context.Context, in, out *os.Root, path string, expected os.FileInfo) error {
	src, err := openWorkspaceReadOnly(in, path)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	info, err := src.Stat()
	if err != nil || !os.SameFile(expected, info) || info.Size() != expected.Size() {
		return errPostgresPITR
	}
	dst, err := out.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	size, copyErr := io.Copy(dst, io.LimitReader(workspaceCopyReader{ctx: ctx, source: src}, info.Size()+1))
	if err := errors.Join(copyErr, dst.Sync(), dst.Close()); err != nil {
		return err
	}
	if size != info.Size() {
		return errPostgresPITR
	}
	return nil
}
