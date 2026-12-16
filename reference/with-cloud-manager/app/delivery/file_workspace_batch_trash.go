package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

func trashWorkspaceBatchItem(ctx context.Context, root *os.Root, item WorkspaceBatchItem) (int64, bool, error) {
	return moveWorkspaceToTrash(ctx, root, item, "", maxTrashFileBytes, -1, nil)
}

func moveWorkspaceToTrash(ctx context.Context, root *os.Root, item WorkspaceBatchItem, mount workspaceBoundary, limit, size int64,
	authorize func(context.Context) error,
) (int64, bool, error) {
	lock, err := root.Open(".")
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = lock.Close() }()
	if err := waitForDeliveryLock(ctx, lock); err != nil {
		return 0, false, err
	}
	source, err := openFileDestination(root, item.Target)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = source.Close() }()
	if err := mount.checkDirectory(source); err != nil {
		return 0, false, err
	}
	if authorize != nil {
		if err := verifyWorkspaceFile(ctx, source, filepath.Base(item.Target), item.SHA256, limit, size, mount); err != nil {
			return 0, false, err
		}
		if err := checkRecycleDirectory(root, workspaceTrash, mount); err != nil {
			return 0, false, err
		}
		if err := authorize(ctx); err != nil {
			return 0, false, err
		}
	}
	if err := root.Mkdir(workspaceTrash, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return 0, false, err
	}
	trash, err := openFileDestination(root, workspaceTrash+"/entry")
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = trash.Close() }()
	if err := mount.checkDirectory(trash); err != nil {
		return 0, false, err
	}
	created := trash.Mkdir(item.TrashID, 0700)
	if created != nil && !errors.Is(created, os.ErrExist) {
		return 0, false, created
	}
	if created == nil {
		defer func() { _ = trash.Remove(item.TrashID) }()
	}
	entry, err := openFileDestination(trash, item.TrashID+"/payload")
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = entry.Close() }()
	if err := mount.checkDirectory(entry); err != nil {
		return 0, false, err
	}
	return moveWorkspaceBatchFile(ctx, root, trash, entry, source, item, mount, limit, size, authorize)
}

func moveWorkspaceBatchFile(ctx context.Context, root, trash, entry, source *os.Root, item WorkspaceBatchItem,
	mount workspaceBoundary, limit, size int64, authorize func(context.Context) error,
) (int64, bool, error) {
	previous, present, err := workspaceTrashBatchIntent(entry, item)
	if err != nil {
		return 0, false, err
	}
	if present {
		if mount != "" {
			if err := checkWorkspaceBatchPayload(entry, limit, mount); err != nil && !errors.Is(err, os.ErrNotExist) {
				return 0, false, err
			}
		}
		replayed, actual, err := matchWorkspaceFile(ctx, entry, "payload", item.SHA256)
		if err != nil {
			return 0, false, err
		}
		if replayed {
			if actual != previous.Bytes || size >= 0 && actual != size {
				return 0, false, errWorkspaceCopyConflict
			}
			return actual, true, syncWorkspaceFolder(source)
		}
	}

	name := filepath.Base(item.Target)
	input, info, err := openWorkspaceRegularFile(source, name)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = input.Close() }()
	if info.Size() > limit || size >= 0 && info.Size() != size {
		return 0, false, errSiteFiles
	}
	if err := mount.check(input); err != nil {
		return 0, false, err
	}
	if err := streamWorkspaceCopy(ctx, io.Discard, input, info, item.SHA256); err != nil {
		return 0, false, err
	}
	receipt := WorkspaceTrashReceipt{ID: item.TrashID, Path: item.Target, Bytes: info.Size(), SHA256: item.SHA256}
	if present && previous != receipt {
		return 0, false, errWorkspaceCopyConflict
	}
	if !present {
		raw, err := json.Marshal(receipt)
		if err != nil {
			return 0, false, err
		}
		if err := publishSiteContent(entry, "receipt.json", raw); err != nil {
			return 0, false, err
		}
	}
	if err := errors.Join(syncWorkspaceFolder(entry), syncWorkspaceFolder(trash), syncWorkspaceFolder(root)); err != nil {
		return 0, false, err
	}
	if authorize != nil {
		if err := authorize(ctx); err != nil {
			return 0, false, err
		}
	}
	latest, err := source.Lstat(name)
	if err != nil || !os.SameFile(info, latest) || latest.Size() != info.Size() || !latest.ModTime().Equal(info.ModTime()) || latest.Mode() != info.Mode() {
		return 0, false, errWorkspaceCopyConflict
	}
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	target := filepath.Join(workspaceTrash, item.TrashID, "payload")
	if err := root.Rename(filepath.FromSlash(item.Target), target); err != nil {
		return 0, false, err
	}
	return receipt.Bytes, false, errors.Join(syncWorkspaceFolder(entry), syncWorkspaceFolder(source))
}

func workspaceTrashBatchIntent(entry *os.Root, item WorkspaceBatchItem) (WorkspaceTrashReceipt, bool, error) {
	var receipt WorkspaceTrashReceipt
	_, err := entry.Lstat("receipt.json")
	if errors.Is(err, os.ErrNotExist) {
		if _, err := entry.Lstat("payload"); !errors.Is(err, os.ErrNotExist) {
			return receipt, false, errWorkspaceCopyConflict
		}
		return receipt, false, nil
	}
	if err != nil {
		return receipt, false, err
	}
	raw, err := readSiteDestination(entry, "receipt.json")
	if err != nil || json.Unmarshal(raw, &receipt) != nil || receipt.ID != item.TrashID || receipt.Path != item.Target || receipt.SHA256 != item.SHA256 {
		return receipt, false, errWorkspaceCopyConflict
	}
	return receipt, true, nil
}
