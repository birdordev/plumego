package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

var ErrNativeLNMPReclaimStarted = errors.New("native LNMP reclamation has started")

func CancelNativeLNMPReclaim(ctx context.Context, repository, id, approvalSHA string) (NativeLNMPReclaimResult, error) {
	return cancelNativeLNMPReclaim(ctx, repository, id, approvalSHA, nil, nil)
}

// CancelApprovedNativeLNMPReclaim authorizes cancellation under the same repository lock used by the timer.
func CancelApprovedNativeLNMPReclaim(ctx context.Context, repository string, expected NativeLNMPReclaimObservation,
	authorize func(context.Context) error,
) (NativeLNMPReclaimResult, error) {
	if authorize == nil || !expected.Valid() {
		return NativeLNMPReclaimResult{}, errNativeReclaim
	}
	return cancelNativeLNMPReclaim(ctx, repository, expected.RecoveryPoint, expected.ApprovalSHA, &expected, authorize)
}

func cancelNativeLNMPReclaim(ctx context.Context, repository, id, approvalSHA string, expected *NativeLNMPReclaimObservation,
	authorize func(context.Context) error,
) (_ NativeLNMPReclaimResult, retErr error) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 || !namePattern.MatchString(id) || !hexDigestPattern.MatchString(approvalSHA) {
		return NativeLNMPReclaimResult{}, errNativeReclaim
	}
	if err := verifyNativeReclaimOwnedPath(repository); err != nil {
		return NativeLNMPReclaimResult{}, err
	}
	repo, err := openRecoveryRepository(ctx, repository)
	if err != nil {
		return NativeLNMPReclaimResult{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	root, err := repo.openNativeReclaims()
	if err != nil {
		return NativeLNMPReclaimResult{}, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	job, err := readNativeReclaimForApproval(root, id, approvalSHA)
	host, hostErr := ServiceHostIdentity()
	if err != nil || hostErr != nil || job.ApprovalSHA != approvalSHA || job.Host != host {
		return NativeLNMPReclaimResult{}, errors.Join(errNativeReclaim, err, hostErr)
	}
	if expected != nil && (job.Site != expected.Site || job.RecoverySHA != expected.RecoverySHA || job.TreeSHA != expected.TreeSHA) {
		return NativeLNMPReclaimResult{}, errNativeReclaim
	}
	if job.State == nativeReclaimCancelled {
		if authorize != nil {
			if err := authorize(ctx); err != nil {
				return NativeLNMPReclaimResult{}, err
			}
		}
	} else {
		if job.State != nativeReclaimScheduled {
			return NativeLNMPReclaimResult{}, ErrNativeLNMPReclaimStarted
		}
		parent, err := job.Tree.openParent()
		if err != nil {
			return NativeLNMPReclaimResult{}, err
		}
		defer func() { retErr = errors.Join(retErr, parent.Close()) }()
		detached := ".plumego-lnmp-reclaim-" + job.ApprovalSHA
		if _, err := parent.Lstat(detached); err == nil {
			return NativeLNMPReclaimResult{}, ErrNativeLNMPReclaimStarted
		} else if !errors.Is(err, os.ErrNotExist) {
			return NativeLNMPReclaimResult{}, err
		}
		directory, err := nativeReclaimDirectoryID(parent, filepath.Base(job.Tree.Path))
		if err != nil || directory != job.DirectoryID {
			return NativeLNMPReclaimResult{}, errors.Join(errNativeReclaim, err)
		}
		if authorize != nil {
			if err := authorize(ctx); err != nil {
				return NativeLNMPReclaimResult{}, err
			}
		}
		if err := ctx.Err(); err != nil {
			return NativeLNMPReclaimResult{}, err
		}
		if err := job.advance(root, nativeReclaimCancelled); err != nil {
			return NativeLNMPReclaimResult{}, err
		}
	}
	return NativeLNMPReclaimResult{Site: job.Site, RecoveryPoint: id, ApprovalSHA: approvalSHA, State: job.State}, nil
}
