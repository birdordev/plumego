package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"regexp"
)

var errDatabaseLogArchive = errors.New("database log changed or conflicts with its archive entry")

type DatabaseLogArchiveEntry struct {
	File    string `json:"file"`
	Bytes   int64  `json:"bytes"`
	SHA256  string `json:"sha256"`
	Created bool   `json:"created"`
}

const databaseLogPending = ".db-log-pending"
const databaseLogTemporaryAllowance = 32

var legacyDatabaseLogPending = regexp.MustCompile(`^\.db-log-[A-Z2-7]{26,}$`)

func isDatabaseLogPending(name string) bool {
	return name == databaseLogPending || legacyDatabaseLogPending.MatchString(name)
}

// clearPendingDatabaseLog 只在持有归档目录锁时清理上次中断的暂存文件。
func clearPendingDatabaseLog(root *os.Root) error {
	info, err := root.Lstat(databaseLogPending)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !privateDatabaseLog(info) {
		return errors.Join(errDatabaseLogArchive, err)
	}
	if err := root.Remove(databaseLogPending); err != nil {
		return err
	}
	return syncWorkspaceFolder(root)
}

func privateDatabaseLog(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0
}

func archiveDatabaseLogFile(ctx context.Context, dst *os.Root, name string, source *os.File, info os.FileInfo,
	verify func(*os.File) error,
) (receipt DatabaseLogArchiveEntry, retErr error) {
	if _, err := dst.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return receipt, err
		}
		return replayDatabaseLog(ctx, dst, name, source, info)
	}
	file, err := dst.OpenFile(databaseLogPending, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return receipt, err
	}
	defer func() {
		retErr = errors.Join(retErr, dst.Remove(databaseLogPending))
		if retErr == nil && receipt.Created {
			retErr = syncWorkspaceFolder(dst)
		}
	}()
	hash := sha256.New()
	read := workspaceCopyReader{ctx: ctx, source: source}
	n, copyErr := io.Copy(io.MultiWriter(file, hash), io.LimitReader(read, info.Size()+1))
	if err := errors.Join(copyErr, file.Sync(), file.Close()); err != nil {
		return receipt, err
	}
	latest, err := source.Stat()
	if err != nil || n != info.Size() || !sameIntegrityNode(info, latest) {
		return receipt, errors.Join(errDatabaseLogArchive, err)
	}
	if verify != nil {
		staged, err := openWorkspaceReadOnly(dst, databaseLogPending)
		if err != nil {
			return receipt, err
		}
		if err := errors.Join(verify(staged), staged.Close()); err != nil {
			return receipt, err
		}
	}
	if err := ctx.Err(); err != nil {
		return receipt, err
	}
	if err := dst.Link(databaseLogPending, name); err != nil {
		return receipt, errors.Join(errDatabaseLogArchive, err)
	}
	return DatabaseLogArchiveEntry{File: name, Bytes: n, SHA256: hex.EncodeToString(hash.Sum(nil)), Created: true}, nil
}

func replayDatabaseLog(ctx context.Context, dst *os.Root, name string, source *os.File, sourceInfo os.FileInfo) (_ DatabaseLogArchiveEntry, retErr error) {
	target, info, err := openWorkspaceRegularFile(dst, name)
	if err != nil {
		return DatabaseLogArchiveEntry{}, errors.Join(errDatabaseLogArchive, err)
	}
	defer func() { retErr = errors.Join(retErr, target.Close()) }()
	if !privateDatabaseLog(info) || info.Size() != sourceInfo.Size() {
		return DatabaseLogArchiveEntry{}, errDatabaseLogArchive
	}
	fingerprint, err := digestDatabaseLog(ctx, target, info.Size())
	if err != nil {
		return DatabaseLogArchiveEntry{}, err
	}
	if err := streamWorkspaceCopy(ctx, io.Discard, source, sourceInfo, fingerprint); err != nil {
		return DatabaseLogArchiveEntry{}, errors.Join(errDatabaseLogArchive, err)
	}
	if err := target.Sync(); err != nil {
		return DatabaseLogArchiveEntry{}, err
	}
	current, err := dst.Lstat(name)
	if err != nil || !sameIntegrityNode(info, current) {
		return DatabaseLogArchiveEntry{}, errors.Join(errDatabaseLogArchive, err)
	}
	if err := ctx.Err(); err != nil {
		return DatabaseLogArchiveEntry{}, err
	}
	return DatabaseLogArchiveEntry{File: name, Bytes: info.Size(), SHA256: fingerprint}, syncWorkspaceFolder(dst)
}

func digestDatabaseLog(ctx context.Context, file *os.File, size int64) (string, error) {
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(workspaceCopyReader{ctx: ctx, source: file}, size+1))
	if err != nil || n != size {
		return "", errDatabaseLogArchive
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
