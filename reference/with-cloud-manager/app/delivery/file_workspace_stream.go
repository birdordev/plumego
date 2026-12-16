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

type workspaceCopyReader struct {
	ctx    context.Context
	source io.Reader
}

func (r workspaceCopyReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.source.Read(p)
}

func openWorkspaceRegularFile(root *os.Root, name string) (*os.File, os.FileInfo, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() || before.Size() > maxTrashFileBytes {
		return nil, nil, errWorkspaceCopyConflict
	}
	file, err := openWorkspaceReadOnly(root, name)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil || !os.SameFile(before, info) || !info.Mode().IsRegular() || info.Size() > maxTrashFileBytes {
		_ = file.Close()
		return nil, nil, errWorkspaceCopyConflict
	}
	return file, info, nil
}

func streamWorkspaceCopy(ctx context.Context, dst io.Writer, source *os.File, info os.FileInfo, expected string) error {
	digest := sha256.New()
	reader := io.LimitReader(workspaceCopyReader{ctx: ctx, source: source}, info.Size()+1)
	n, err := io.Copy(io.MultiWriter(dst, digest), reader)
	if err != nil {
		return err
	}
	latest, err := source.Stat()
	if err != nil {
		return err
	}
	if latest.Size() != info.Size() || !latest.ModTime().Equal(info.ModTime()) || latest.Mode() != info.Mode() ||
		n != info.Size() || hex.EncodeToString(digest.Sum(nil)) != expected {
		return errWorkspaceCopyConflict
	}
	return ctx.Err()
}

func matchWorkspaceFile(ctx context.Context, target *os.Root, name, expected string) (bool, int64, error) {
	file, info, err := openWorkspaceRegularFile(target, name)
	if errors.Is(err, os.ErrNotExist) {
		return false, 0, nil
	}
	if err != nil {
		return false, 0, err
	}
	defer func() { _ = file.Close() }()
	if err := streamWorkspaceCopy(ctx, io.Discard, file, info, expected); err != nil {
		return false, 0, err
	}
	current, err := target.Lstat(name)
	if err != nil || !os.SameFile(info, current) || current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
		return false, 0, errWorkspaceCopyConflict
	}
	if err := syncWorkspaceFolder(target); err != nil {
		return false, 0, err
	}
	return true, info.Size(), nil
}

func writeWorkspaceCopy(ctx context.Context, source *os.File, info os.FileInfo, target *os.Root, name, expected string, authorize func(context.Context) error) (_ int64, _ bool, retErr error) {
	temp := ".workspace-copy-" + rand.Text()
	out, err := target.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return 0, false, err
	}
	defer func() { retErr = errors.Join(retErr, target.Remove(temp)) }()
	if err := streamWorkspaceCopy(ctx, out, source, info, expected); err != nil {
		return 0, false, errors.Join(err, out.Close())
	}
	if err := errors.Join(out.Chmod(info.Mode().Perm()), out.Sync(), out.Close()); err != nil {
		return 0, false, err
	}
	if authorize != nil {
		if err := authorize(ctx); err != nil {
			return 0, false, err
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	if err := target.Link(temp, name); err != nil {
		if errors.Is(err, os.ErrExist) {
			replayed, size, err := matchWorkspaceFile(ctx, target, name, expected)
			if err == nil && !replayed {
				err = errWorkspaceCopyConflict
			}
			return size, replayed, err
		}
		return 0, false, err
	}
	if err := syncWorkspaceFolder(target); err != nil {
		return 0, false, err
	}
	return info.Size(), false, nil
}

func syncWorkspaceFolder(dir *os.Root) error {
	folder, err := dir.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(folder.Sync(), folder.Close())
}
