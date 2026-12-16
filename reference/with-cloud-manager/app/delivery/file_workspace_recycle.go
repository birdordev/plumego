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

func verifyWorkspaceFile(ctx context.Context, dir *os.Root, name, expected string, limit, size int64, mount workspaceBoundary) (retErr error) {
	file, info, err := openWorkspaceRegularFile(dir, name)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	if info.Size() > limit || size >= 0 && info.Size() != size {
		return errSiteFiles
	}
	if err := mount.check(file); err != nil {
		return err
	}
	if err := streamWorkspaceCopy(ctx, io.Discard, file, info, expected); err != nil {
		return err
	}
	current, err := dir.Lstat(name)
	if err != nil || !os.SameFile(info, current) || workspaceRangeRevision(info) != workspaceRangeRevision(current) {
		return errors.Join(errWorkspaceCopyConflict, err)
	}
	return nil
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

func (reader *WorkspaceReader) Recycle(ctx context.Context, plan WorkspaceBatchPlan, size int64, authorize func(context.Context) error) (_ string, _ bool, retErr error) {
	if !plan.valid() || len(plan.Items) != 1 || (plan.Action != "trash" && plan.Action != "restore") || size < 0 || size > WorkspaceTransferLimit {
		return "", false, errSiteFiles
	}
	limit := int64(WorkspaceTransferLimit)
	if size == 0 {
		limit, size = WorkspaceDownloadLimit, -1
	}
	item := plan.Items[0]
	trash, err := reader.checkedRecycleEntry(ctx, item, limit, size)
	if trash != nil {
		defer func() { retErr = errors.Join(retErr, trash.Close()) }()
	}
	if plan.Action == "trash" {
		if err == nil {
			return "trashed", false, nil
		}
		if authorize == nil || !errors.Is(err, os.ErrNotExist) {
			return "", false, err
		}
		dispatched := false
		_, _, err := moveWorkspaceToTrash(ctx, reader.root, item, reader.mount, limit, size, func(call context.Context) error {
			if err := authorize(call); err != nil {
				return err
			}
			dispatched = true
			return nil
		})
		if err != nil {
			return "", dispatched, err
		}
		return "trashed", dispatched, nil
	}
	if err != nil {
		return "", false, err
	}
	return reader.restoreRecycleEntry(ctx, trash, item, limit, size, authorize)
}

func (reader *WorkspaceReader) restoreRecycleEntry(ctx context.Context, trash *os.Root, item WorkspaceBatchItem,
	limit, size int64, authorize func(context.Context) error,
) (_ string, _ bool, retErr error) {
	target, err := openFileDestination(reader.root, item.Target)
	if err != nil {
		return "", false, err
	}
	defer func() { retErr = errors.Join(retErr, target.Close()) }()
	if err := reader.mount.checkDirectory(target); err != nil {
		return "", false, err
	}
	name := filepath.Base(item.Target)
	err = verifyWorkspaceFile(ctx, target, name, item.SHA256, limit, size, reader.mount)
	if err == nil {
		return "restored", false, nil
	}
	if authorize == nil || !errors.Is(err, os.ErrNotExist) {
		return "", false, err
	}
	source, info, err := openWorkspaceRegularFile(trash, "payload")
	if err != nil {
		return "", false, err
	}
	defer func() { retErr = errors.Join(retErr, source.Close()) }()
	if info.Size() > limit || size >= 0 && info.Size() != size {
		return "", false, errWorkspaceCopyConflict
	}
	if err := reader.mount.check(source); err != nil {
		return "", false, err
	}
	dispatched := false
	gate := func(call context.Context) error {
		if err := authorize(call); err != nil {
			return err
		}
		dispatched = true
		return nil
	}
	if _, _, err := writeWorkspaceCopy(ctx, source, info, target, name, item.SHA256, gate); err != nil {
		return "", dispatched, err
	}
	if err := verifyWorkspaceFile(ctx, target, name, item.SHA256, limit, info.Size(), reader.mount); err != nil {
		return "", dispatched, err
	}
	return "restored", dispatched, nil
}

func (reader *WorkspaceReader) checkedRecycleEntry(ctx context.Context, item WorkspaceBatchItem, limit, size int64) (*os.Root, error) {
	receiptPath := filepath.ToSlash(filepath.Join(workspaceTrash, item.TrashID, "receipt.json"))
	if _, err := reader.root.Lstat(receiptPath); err != nil {
		return nil, err
	}
	dir, receipt, err := openWorkspaceTrashWithMount(reader.root, item.TrashID, reader.mount)
	if err != nil {
		return nil, err
	}
	if receipt.Path != item.Target || receipt.SHA256 != item.SHA256 || receipt.Bytes < 0 || receipt.Bytes > limit || size >= 0 && receipt.Bytes != size {
		return nil, errors.Join(errSiteFiles, dir.Close())
	}
	if err := verifyWorkspaceFile(ctx, dir, "payload", item.SHA256, limit, receipt.Bytes, reader.mount); err != nil {
		return nil, errors.Join(err, dir.Close())
	}
	return dir, nil
}
