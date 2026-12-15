package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

func (s projectDataReclaimSession) verifyDirectory(name string) error {
	info, err := s.parent.Lstat(name)
	if err != nil {
		return err
	}
	id, _ := workspaceRangeStat(info)
	if id == "" || !info.IsDir() || info.Mode().Perm()&0077 != 0 || sum([]byte(id)) != s.plan.DirectorySHA {
		return ErrProjectReleaseIneligible
	}
	return checkNativeReclaimMounts(filepath.Join(s.parent.Name(), name))
}

func (s projectDataReclaimSession) verifyTree(ctx context.Context, name string) error {
	if err := s.verifyDirectory(name); err != nil {
		return err
	}
	tree, err := nativeReclaimContents(ctx, s.parent, name)
	if err != nil || sum([]byte(s.plan.DirectorySHA+"\x00"+tree)) != s.plan.TreeSHA {
		return errors.Join(ErrProjectReleaseIneligible, err)
	}
	return s.verifyDirectory(name)
}

func protectedMarker(root *os.Root, name, digest string) (bool, error) {
	raw, err := readSiteDestination(root, name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || string(raw) != digest {
		return false, errors.Join(ErrProjectReleaseIneligible, err)
	}
	return true, nil
}

func publishProtectedMarker(root *os.Root, name, digest string) error {
	exists, err := protectedMarker(root, name, digest)
	if err != nil {
		return err
	}
	if !exists {
		if err := publishSiteContent(root, name, []byte(digest)); err != nil {
			return err
		}
	}
	return syncWorkspaceFolder(root)
}

func (s projectDataReclaimSession) apply(ctx context.Context, request projectDataReclaimRequest) error {
	detached := filepath.Join(s.quarantine, "data")
	armed, err := protectedMarker(s.journal, projectDataReclaimApproval, s.markerSHA)
	if err != nil {
		return err
	}
	purging, err := protectedMarker(s.journal, projectDataReclaimPurging, s.markerSHA)
	if err != nil {
		return err
	}
	complete, err := protectedMarker(s.journal, projectDataReclaimComplete, s.markerSHA)
	if err != nil || purging && !armed || complete && !purging {
		return errors.Join(ErrProjectReleaseIneligible, err)
	}
	_, activeErr := s.parent.Lstat(s.active)
	_, detachedErr := s.parent.Lstat(detached)
	if activeErr != nil && !errors.Is(activeErr, os.ErrNotExist) ||
		detachedErr != nil && !errors.Is(detachedErr, os.ErrNotExist) {
		return errors.Join(activeErr, detachedErr)
	}
	if complete {
		if activeErr == nil || detachedErr == nil {
			return ErrProjectReleaseIneligible
		}
		return s.repo.requireProjectDataPin(s.plan.Snapshot)
	}
	switch {
	case activeErr == nil:
		if detachedErr == nil || purging {
			return ErrProjectReleaseIneligible
		}
		if request.authorize == nil {
			if !request.resume {
				return errProjectDataReclaimPending
			}
			if err := s.verifyDirectory(s.active); err != nil {
				return err
			}
			if armed {
				// 原执行租约已让位于对账租约，撤下尚未使用的隔离许可。
				if err := s.journal.Remove(projectDataReclaimApproval); err != nil {
					return err
				}
				if err := syncWorkspaceFolder(s.journal); err != nil {
					return err
				}
			}
			return ErrProjectDataReclaimNotStarted
		}
		if err := s.detach(ctx, detached, request.authorize); err != nil {
			return err
		}
	case !armed:
		return errProjectDataReclaimPending
	case detachedErr != nil && !purging:
		return ErrProjectReleaseIneligible
	default:
		if err := s.repo.requireProjectDataPin(s.plan.Snapshot); err != nil {
			return err
		}
	}
	if request.authorize == nil && !request.resume {
		return errProjectDataReclaimPending
	}
	if !purging {
		if err := s.verifyQuarantine(); err != nil {
			return err
		}
		if err := s.syncDetach(); err != nil {
			return err
		}
		if err := s.verifyTree(ctx, detached); err != nil {
			return err
		}
		if err := publishProtectedMarker(s.journal, projectDataReclaimPurging, s.markerSHA); err != nil {
			return err
		}
	}
	return s.finish(ctx, detached)
}

func (s projectDataReclaimSession) detach(ctx context.Context, detached string, authorize func(context.Context) error) error {
	if err := s.verifyTree(ctx, s.active); err != nil {
		return err
	}
	if err := errors.Join(s.verifyRetired(ctx), ctx.Err()); err != nil {
		return err
	}
	if err := authorize(ctx); err != nil {
		return restorePhase("authorization", err)
	}
	if err := errors.Join(s.verifyTree(ctx, s.active), ctx.Err()); err != nil {
		return err
	}
	if err := s.repo.pinProjectData(s.plan.Snapshot); err != nil {
		return err
	}
	if err := publishProtectedMarker(s.journal, projectDataReclaimApproval, s.markerSHA); err != nil {
		return err
	}
	if err := s.parent.Mkdir(s.quarantine, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if err := s.verifyQuarantine(); err != nil {
		return err
	}
	if err := errors.Join(syncWorkspaceFolder(s.parent), s.verifyRetired(ctx), ctx.Err()); err != nil {
		return err
	}
	if err := s.parent.Rename(s.active, detached); err != nil {
		return err
	}
	return nil
}

func (s projectDataReclaimSession) syncDetach() error {
	quarantine, err := s.parent.OpenRoot(s.quarantine)
	if err != nil {
		return err
	}
	return errors.Join(syncWorkspaceFolder(quarantine), quarantine.Close(), syncWorkspaceFolder(s.parent))
}

func (s projectDataReclaimSession) verifyQuarantine() error {
	info, err := s.parent.Lstat(s.quarantine)
	if err != nil {
		return err
	}
	if !info.IsDir() || !lnmpRootOwned(info) || info.Mode().Perm() != 0700 {
		return ErrProjectReleaseIneligible
	}
	return checkNativeReclaimMounts(filepath.Join(s.parent.Name(), s.quarantine))
}

func (s projectDataReclaimSession) finish(ctx context.Context, detached string) error {
	if _, err := s.parent.Lstat(s.active); !errors.Is(err, os.ErrNotExist) {
		return errors.Join(ErrProjectReleaseIneligible, err)
	}
	if err := s.verifyQuarantine(); err == nil {
		if err := s.verifyDirectory(detached); err == nil {
			if err := errors.Join(s.verifyRetired(ctx), ctx.Err()); err != nil {
				return err
			}
			if err := s.parent.RemoveAll(detached); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := s.syncDetach(); err != nil {
			return err
		}
		if err := s.parent.Remove(s.quarantine); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := syncWorkspaceFolder(s.parent); err != nil {
		return err
	}
	return publishProtectedMarker(s.journal, projectDataReclaimComplete, s.markerSHA)
}
