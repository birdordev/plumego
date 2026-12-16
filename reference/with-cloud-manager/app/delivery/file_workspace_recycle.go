package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
)

func (reader *WorkspaceReader) FileDigest(ctx context.Context, path string) (string, error) {
	return reader.fileDigest(ctx, path, WorkspaceDownloadLimit, -1)
}

func (reader *WorkspaceReader) TransferDigest(ctx context.Context, path string) (string, int64, error) {
	return reader.readFileDigest(ctx, path, WorkspaceTransferLimit, -1)
}

func (reader *WorkspaceReader) fileDigest(ctx context.Context, path string, limit, size int64) (string, error) {
	digest, _, err := reader.readFileDigest(ctx, path, limit, size)
	return digest, err
}

func (reader *WorkspaceReader) readFileDigest(ctx context.Context, path string, limit, size int64) (string, int64, error) {
	if !ValidWorkspacePath(path) {
		return "", 0, errSiteFiles
	}
	dir, err := openFileDestination(reader.root, path)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = dir.Close() }()
	if err := reader.mount.checkDirectory(dir); err != nil {
		return "", 0, err
	}
	name := filepath.Base(path)
	file, info, err := openWorkspaceRegularFile(dir, name)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = file.Close() }()
	if info.Size() > limit || size >= 0 && info.Size() != size {
		return "", 0, errSiteFiles
	}
	if err := reader.mount.check(file); err != nil {
		return "", 0, err
	}
	revision := workspaceRangeRevision(info)
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(workspaceCopyReader{ctx: ctx, source: file}, info.Size()+1))
	if err != nil {
		return "", 0, err
	}
	current, err := dir.Lstat(name)
	if err != nil || revision == "" || n != info.Size() || !os.SameFile(info, current) || workspaceRangeRevision(current) != revision {
		return "", 0, errSiteFiles
	}
	return hex.EncodeToString(hash.Sum(nil)), n, ctx.Err()
}

func verifyWorkspaceFile(ctx context.Context, dir *os.Root, name, expected string, limit int64, mount workspaceBoundary) error {
	file, info, err := openWorkspaceRegularFile(dir, name)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	if info.Size() > limit {
		return errSiteFiles
	}
	if err := mount.check(file); err != nil {
		return err
	}
	return streamWorkspaceCopy(ctx, io.Discard, file, info, expected)
}

func checkWorkspaceBatchPayload(dir *os.Root, limit int64, mount workspaceBoundary) error {
	file, info, err := openWorkspaceRegularFile(dir, "payload")
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	if info.Size() > limit {
		return errSiteFiles
	}
	return mount.check(file)
}

func checkRecycleDirectory(root *os.Root, path string, mount workspaceBoundary) error {
	if _, err := root.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	dir, err := openFileDestination(root, filepath.ToSlash(filepath.Join(path, "payload")))
	if err != nil {
		return err
	}
	return errors.Join(mount.checkDirectory(dir), dir.Close())
}

func (reader *WorkspaceReader) Recycle(ctx context.Context, plan WorkspaceBatchPlan, authorize func(context.Context) error) (string, bool) {
	if !plan.valid() || len(plan.Items) != 1 || (plan.Action != "trash" && plan.Action != "restore") {
		return "", false
	}
	item := plan.Items[0]
	trash, err := reader.checkedRecycleEntry(ctx, item)
	if trash != nil {
		defer func() { _ = trash.Close() }()
	}
	if plan.Action == "trash" {
		if err == nil {
			return "trashed", false
		}
		if authorize == nil || !errors.Is(err, os.ErrNotExist) {
			return "", false
		}
		dispatched := false
		_, _, err := moveWorkspaceToTrash(ctx, reader.root, item, reader.mount, WorkspaceDownloadLimit, func(call context.Context) error {
			if err := authorize(call); err != nil {
				return err
			}
			dispatched = true
			return nil
		})
		if err != nil {
			return "", dispatched
		}
		return "trashed", dispatched
	}
	if err != nil {
		return "", false
	}
	target, err := openFileDestination(reader.root, item.Target)
	if err != nil {
		return "", false
	}
	defer func() { _ = target.Close() }()
	if err := reader.mount.checkDirectory(target); err != nil {
		return "", false
	}
	name := filepath.Base(item.Target)
	err = verifyWorkspaceFile(ctx, target, name, item.SHA256, WorkspaceDownloadLimit, reader.mount)
	if err == nil {
		return "restored", false
	}
	if authorize == nil || !errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	source, info, err := openWorkspaceRegularFile(trash, "payload")
	if err != nil {
		return "", false
	}
	defer func() { _ = source.Close() }()
	if info.Size() > WorkspaceDownloadLimit || reader.mount.check(source) != nil || authorize(ctx) != nil {
		return "", false
	}
	if _, _, err := writeWorkspaceCopy(ctx, source, info, target, name, item.SHA256); err != nil {
		return "", true
	}
	if err := verifyWorkspaceFile(ctx, target, name, item.SHA256, WorkspaceDownloadLimit, reader.mount); err != nil {
		return "", true
	}
	return "restored", true
}

func (reader *WorkspaceReader) checkedRecycleEntry(ctx context.Context, item WorkspaceBatchItem) (*os.Root, error) {
	receiptPath := filepath.ToSlash(filepath.Join(workspaceTrash, item.TrashID, "receipt.json"))
	if _, err := reader.root.Lstat(receiptPath); err != nil {
		return nil, err
	}
	dir, receipt, err := openWorkspaceTrashWithMount(reader.root, item.TrashID, reader.mount)
	if err != nil {
		return nil, err
	}
	if receipt.Path != item.Target || receipt.SHA256 != item.SHA256 || receipt.Bytes < 0 || receipt.Bytes > WorkspaceDownloadLimit {
		return nil, errors.Join(errSiteFiles, dir.Close())
	}
	if err := verifyWorkspaceFile(ctx, dir, "payload", item.SHA256, receipt.Bytes, reader.mount); err != nil {
		return nil, errors.Join(err, dir.Close())
	}
	return dir, nil
}
