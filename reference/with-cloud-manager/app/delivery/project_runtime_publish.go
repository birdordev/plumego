package delivery

import (
	"errors"
	"os"
)

func (p ProjectRuntimeInstallProfile) publishRuntimeVersion(root, staging *os.Root, originalParent os.FileInfo) (published bool, retErr error) {
	currentRoot, err := os.Lstat(p.Root)
	if err != nil {
		return false, errors.Join(ErrProjectRuntimeIneligible, err)
	}
	heldRoot, err := root.Stat(".")
	if err != nil || !os.SameFile(currentRoot, heldRoot) {
		return false, errors.Join(ErrProjectRuntimeIneligible, err)
	}
	parentCreated := originalParent == nil
	if parentCreated {
		if err := root.Mkdir(p.Kind, 0o755); err != nil {
			return false, errors.Join(ErrProjectRuntimeIneligible, err)
		}
	}
	currentParent, err := root.Lstat(p.Kind)
	if err != nil || !currentParent.IsDir() || !lnmpRootOwned(currentParent) ||
		(!parentCreated && (currentParent.Mode().Perm() != 0o755 || !os.SameFile(originalParent, currentParent))) {
		return false, errors.Join(ErrProjectRuntimeIneligible, err)
	}
	parent, err := root.OpenRoot(p.Kind)
	if err != nil {
		return false, errors.Join(ErrProjectRuntimeIneligible, err)
	}
	defer func() { retErr = errors.Join(retErr, parent.Close()) }()
	heldParent, err := parent.Stat(".")
	if err != nil || !os.SameFile(currentParent, heldParent) {
		return false, errors.Join(ErrProjectRuntimeIneligible, err)
	}
	if parentCreated {
		if err := errors.Join(parent.Chmod(".", 0o755), syncWorkspaceFolder(root)); err != nil {
			return false, err
		}
	}
	published, err = renameWorkspaceDirectory(staging, "version", parent, p.Version)
	if errors.Is(err, errWorkspaceCopyConflict) {
		return false, errors.Join(ErrProjectRuntimeIneligible, err)
	}
	if err != nil {
		return published, err
	}
	return published, errors.Join(syncWorkspaceFolder(staging), syncWorkspaceFolder(parent))
}
