package delivery

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
)

func (reader *WorkspaceReader) PublishUpload(ctx context.Context, path, digest string, size int64,
	fetch func(context.Context, int64) ([]byte, error), authorize func(context.Context) error,
) (dispatched bool, resultErr error) {
	if !ValidWorkspacePath(path) || !hexDigestPattern.MatchString(digest) || size < 0 || size > WorkspaceUploadLimit ||
		fetch == nil || authorize == nil {
		return false, errSiteFiles
	}
	dir, err := openFileDestination(reader.root, path)
	if err != nil {
		return false, err
	}
	defer func() { resultErr = errors.Join(resultErr, dir.Close()) }()
	if err := reader.mount.checkDirectory(dir); err != nil {
		return false, err
	}
	name := filepath.Base(path)
	if _, err := dir.Lstat(name); err == nil {
		return false, errWorkspaceCopyConflict
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	staged := ".workspace-upload-" + rand.Text()
	file, err := dir.OpenFile(staged, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return false, err
	}
	defer func() {
		resultErr = errors.Join(resultErr, dir.Remove(staged))
		if dispatched {
			resultErr = errors.Join(resultErr, syncWorkspaceFolder(dir))
		}
	}()
	if err := writeWorkspaceUpload(ctx, file, size, digest, fetch); err != nil {
		return false, err
	}
	if err := authorize(ctx); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := dir.Link(staged, name); err != nil {
		return false, err
	}
	return true, nil
}

func (reader *WorkspaceReader) VerifyUpload(ctx context.Context, path, digest string, size int64) error {
	if size < 0 || size > WorkspaceUploadLimit || !hexDigestPattern.MatchString(digest) {
		return errSiteFiles
	}
	actual, err := reader.fileDigest(ctx, path, WorkspaceUploadLimit, size)
	if err != nil {
		return err
	}
	if actual != digest {
		return errWorkspaceCopyConflict
	}
	return nil
}

func writeWorkspaceUpload(ctx context.Context, file *os.File, size int64, digest string,
	fetch func(context.Context, int64) ([]byte, error),
) (retErr error) {
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	hash := sha256.New()
	out := io.MultiWriter(file, hash)
	for offset := int64(0); offset < size; {
		part, err := fetch(ctx, offset)
		if err != nil {
			return err
		}
		want := min(WorkspaceRangeBytes, size-offset)
		if int64(len(part)) != want {
			return errSiteFiles
		}
		if _, err := out.Write(part); err != nil {
			return err
		}
		offset += want
	}
	if hex.EncodeToString(hash.Sum(nil)) != digest {
		return errWorkspaceCopyConflict
	}
	return file.Sync()
}
