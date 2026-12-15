package delivery

import (
	"context"
	"errors"
	"io/fs"
	"os"
)

func workspaceExclusiveRenameSupported(stage *os.Root) (bool, error) {
	const source, target = "rename-probe", "rename-probe-result"
	if err := stage.Mkdir(source, 0700); err != nil {
		return false, err
	}
	_, err := renameWorkspaceDirectory(stage, source, stage, target)
	if err == errors.ErrUnsupported {
		return false, nil
	}
	return err == nil, err
}

func (r *WorkspaceReader) publishStagedExtraction(ctx context.Context, plan WorkspaceArchive, stage, staged, parent *os.Root,
	tree, name, digest string, authorize func(context.Context) error,
) (bool, error) {
	if err := r.walkWorkspaceArchive(ctx, staged, ".", func(rel string, entry fs.DirEntry) error {
		if !entry.IsDir() {
			return nil
		}
		folder, err := staged.Open(rel)
		if err != nil {
			return err
		}
		return errors.Join(folder.Sync(), folder.Close())
	}); err != nil {
		return false, err
	}
	if err := errors.Join(syncWorkspaceFolder(staged), syncWorkspaceFolder(stage)); err != nil {
		return false, err
	}
	info, err := staged.Stat(".")
	if err != nil {
		return false, err
	}
	if err := r.authorizeArchive(ctx, plan, digest, info, authorize); err != nil {
		return false, err
	}
	current, err := stage.Lstat(tree)
	if err != nil || !os.SameFile(current, info) {
		return false, errors.Join(errWorkspaceCopyConflict, err)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	changed, err := renameWorkspaceDirectory(stage, tree, parent, name)
	if err != nil {
		return changed, err
	}
	if err := syncWorkspaceFolder(stage); err != nil {
		return true, err
	}
	observed, err := r.ObserveArchive(ctx, plan)
	if err != nil || !observed {
		return true, errors.Join(errWorkspaceCopyConflict, err)
	}
	return true, nil
}
