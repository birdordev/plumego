package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
)

func (p PostgresPITRApprovalProfile) freezeWAL(ctx context.Context, destination string) (_ string, retErr error) {
	source, err := os.OpenRoot(p.Restore.WALArchive)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, source.Close()) }()
	const maxWALFiles = 4096
	entries, err := fs.ReadDir(source.FS(), ".")
	if err != nil || len(entries) == 0 || len(entries) > maxWALFiles+databaseLogTemporaryAllowance {
		return "", errPostgresPITR
	}
	var target *os.Root
	if destination != "" {
		if err := os.Mkdir(destination, 0700); err != nil {
			return "", err
		}
		target, err = os.OpenRoot(destination)
		if err != nil {
			return "", err
		}
		defer func() { retErr = errors.Join(retErr, target.Close()) }()
	}
	digest := sha256.New()
	remaining, segments, files := p.Restore.MaxBytes, 0, 0
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		name := entry.Name()
		switch {
		case postgresSegmentName.MatchString(name):
			segments++
		case name == postgresArchiveMarker, postgresArchiveMeta.MatchString(name):
		case isDatabaseLogPending(name):
			info, err := source.Lstat(name)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil || !privateDatabaseLog(info) {
				return "", errors.Join(errPostgresPITR, err)
			}
			continue
		default:
			return "", errPostgresPITR
		}
		files++
		if files > maxWALFiles {
			return "", errPostgresPITR
		}
		fingerprint, size, err := freezePostgresWALFile(ctx, source, target, name, remaining)
		if err != nil {
			return "", err
		}
		remaining -= size
		if _, err := fmt.Fprintf(digest, "%s\x00%d\x00%s\n", name, size, fingerprint); err != nil {
			return "", err
		}
	}
	if segments == 0 {
		return "", errPostgresPITR
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func freezePostgresWALFile(ctx context.Context, source, target *os.Root, name string, limit int64) (_ string, _ int64, retErr error) {
	before, err := source.Lstat(name)
	if err != nil || !before.Mode().IsRegular() || before.Mode().Perm()&0077 != 0 || before.Size() <= 0 || before.Size() > limit {
		return "", 0, errPostgresPITR
	}
	input, err := openWorkspaceReadOnly(source, name)
	if err != nil {
		return "", 0, err
	}
	defer func() { retErr = errors.Join(retErr, input.Close()) }()
	actual, err := input.Stat()
	if err != nil || !os.SameFile(before, actual) || actual.Size() != before.Size() {
		return "", 0, errPostgresPITR
	}
	digest := sha256.New()
	var writer io.Writer = digest
	var output *os.File
	if target != nil {
		output, err = target.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return "", 0, err
		}
		writer = io.MultiWriter(digest, output)
	}
	size, err := io.Copy(writer, io.LimitReader(workspaceCopyReader{ctx: ctx, source: input}, before.Size()+1))
	if output != nil {
		err = errors.Join(err, output.Sync(), output.Close())
	}
	current, statErr := input.Stat()
	if err != nil || statErr != nil || size != before.Size() || !current.ModTime().Equal(actual.ModTime()) {
		return "", 0, errPostgresPITR
	}
	return hex.EncodeToString(digest.Sum(nil)), size, nil
}

func postgresPITRSeal(ctx context.Context, root *os.Root) (string, error) {
	if _, err := root.Lstat("data/postmaster.pid"); !errors.Is(err, os.ErrNotExist) {
		return "", errPostgresPITR
	}
	digest := sha256.New()
	for _, name := range [...]string{"data/global/pg_control", "data/backup_manifest", "data/postgresql.conf",
		"data/postgresql.auto.conf", "data/recovery.signal", "data/pg_hba.conf"} {
		info, err := root.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 64<<20 {
			return "", errPostgresPITR
		}
		hash, err := hashProjectRuntimeFile(ctx, root, name, info.Size())
		if err != nil {
			return "", err
		}
		if _, err := fmt.Fprintf(digest, "%s\x00%s\n", name, hash); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}
