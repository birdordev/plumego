package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

func CancelNativeLNMPReclaim(ctx context.Context, repository, id, approvalSHA string) (_ NativeLNMPReclaimResult, retErr error) {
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
	job, err := readNativeReclaimJob(root, id)
	host, hostErr := ServiceHostIdentity()
	if err != nil || hostErr != nil || job.ApprovalSHA != approvalSHA || job.Host != host {
		return NativeLNMPReclaimResult{}, errors.Join(errNativeReclaim, err, hostErr)
	}
	if job.State != nativeReclaimCancelled {
		if job.State != nativeReclaimScheduled {
			return NativeLNMPReclaimResult{}, errNativeReclaim
		}
		parent, err := job.Tree.openParent()
		if err != nil {
			return NativeLNMPReclaimResult{}, err
		}
		defer func() { retErr = errors.Join(retErr, parent.Close()) }()
		detached := ".plumego-lnmp-reclaim-" + job.ApprovalSHA
		if _, err := parent.Lstat(detached); !errors.Is(err, os.ErrNotExist) {
			return NativeLNMPReclaimResult{}, errors.Join(errNativeReclaim, err)
		}
		if _, err := parent.Lstat(filepath.Base(job.Tree.Path)); err != nil {
			return NativeLNMPReclaimResult{}, err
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
