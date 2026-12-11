package delivery

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
)

var errDatabaseLogArchive = errors.New("database log changed or conflicts with its archive entry")

type DatabaseLogArchiveEntry struct {
	File    string `json:"file"`
	Bytes   int64  `json:"bytes"`
	SHA256  string `json:"sha256"`
	Created bool   `json:"created"`
}

func archiveDatabaseLogFile(ctx context.Context, dst *os.Root, name string, source *os.File, info os.FileInfo,
	verify func(*os.File) error,
) (DatabaseLogArchiveEntry, error) {
	temporary := ".db-log-" + rand.Text()
	file, err := dst.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return DatabaseLogArchiveEntry{}, err
	}
	defer func() { _ = dst.Remove(temporary) }()
	hash := sha256.New()
	read := workspaceCopyReader{ctx: ctx, source: source}
	n, copyErr := io.Copy(io.MultiWriter(file, hash), io.LimitReader(read, info.Size()+1))
	if err := errors.Join(copyErr, file.Sync(), file.Close()); err != nil {
		return DatabaseLogArchiveEntry{}, err
	}
	latest, err := source.Stat()
	if err != nil || n != info.Size() || latest.Size() != n || !latest.ModTime().Equal(info.ModTime()) || ctx.Err() != nil {
		return DatabaseLogArchiveEntry{}, errDatabaseLogArchive
	}
	if verify != nil {
		staged, err := dst.Open(temporary)
		if err != nil {
			return DatabaseLogArchiveEntry{}, err
		}
		if err := errors.Join(verify(staged), staged.Close()); err != nil {
			return DatabaseLogArchiveEntry{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return DatabaseLogArchiveEntry{}, err
	}
	receipt := DatabaseLogArchiveEntry{File: name, Bytes: n, SHA256: hex.EncodeToString(hash.Sum(nil))}
	if err := dst.Link(temporary, name); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return DatabaseLogArchiveEntry{}, err
		}
		existing, err := dst.Lstat(name)
		if err != nil || !existing.Mode().IsRegular() || existing.Mode().Perm()&0077 != 0 || existing.Size() != n {
			return DatabaseLogArchiveEntry{}, errDatabaseLogArchive
		}
		if matches, _, err := matchWorkspaceFile(ctx, dst, name, receipt.SHA256); err != nil || !matches {
			return DatabaseLogArchiveEntry{}, errDatabaseLogArchive
		}
		return receipt, nil
	}
	receipt.Created = true
	return receipt, syncWorkspaceFolder(dst)
}

func digestDatabaseLog(ctx context.Context, file *os.File, size int64) (string, error) {
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(workspaceCopyReader{ctx: ctx, source: file}, size+1))
	if err != nil || n != size {
		return "", errDatabaseLogArchive
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
