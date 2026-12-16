package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

type NativeLNMPReclaimObservation struct {
	NativeLNMPReclaimResult
	RecoverySHA string    `json:"recovery_sha256"`
	TreeSHA     string    `json:"tree_sha256"`
	NotBefore   time.Time `json:"not_before"`
}

func readNativeReclaimForApproval(root *os.Root, point, approval string) (nativeReclaimJob, error) {
	job, err := readNativeReclaimJob(root, point)
	if errors.Is(err, os.ErrNotExist) || err == nil && job.ApprovalSHA != approval {
		return readNativeReclaimRecord(root, nativeReclaimHistoryName(approval), point)
	}
	return job, err
}

func (o NativeLNMPReclaimObservation) Valid() bool {
	return namePattern.MatchString(o.Site) && namePattern.MatchString(o.RecoveryPoint) &&
		hexDigestPattern.MatchString(o.ApprovalSHA) && hexDigestPattern.MatchString(o.RecoverySHA) &&
		hexDigestPattern.MatchString(o.TreeSHA) && validRecoveryProtectionDeadline(o.NotBefore) &&
		(o.State == nativeReclaimScheduled || o.State == nativeReclaimPurging ||
			o.State == nativeReclaimComplete || o.State == nativeReclaimCancelled)
}

// ObserveNativeLNMPReclaim reads the atomically published journal without running reclamation.
func ObserveNativeLNMPReclaim(ctx context.Context, repository, point, approval string) (_ NativeLNMPReclaimObservation, retErr error) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return NativeLNMPReclaimObservation{}, errors.ErrUnsupported
	}
	if !namePattern.MatchString(point) || !hexDigestPattern.MatchString(approval) {
		return NativeLNMPReclaimObservation{}, errNativeReclaim
	}
	if err := ctx.Err(); err != nil {
		return NativeLNMPReclaimObservation{}, err
	}
	dir := filepath.Join(repository, recoveryPointDirectory)
	if !safeAbsolute(repository) {
		return NativeLNMPReclaimObservation{}, errNativeReclaim
	}
	if err := verifyNativeReclaimOwnedPath(dir); err != nil {
		return NativeLNMPReclaimObservation{}, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return NativeLNMPReclaimObservation{}, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	job, err := readNativeReclaimForApproval(root, point, approval)
	if err != nil {
		return NativeLNMPReclaimObservation{}, err
	}
	host, err := ServiceHostIdentity()
	if err != nil || job.Host != host || job.ApprovalSHA != approval {
		return NativeLNMPReclaimObservation{}, errors.Join(errNativeReclaim, err)
	}
	hold, err := readRecoveryPointHold(root, point, job.RecoverySHA)
	if err != nil {
		return NativeLNMPReclaimObservation{}, err
	}
	if hold.Before(job.ProtectUntil) {
		if job.State != nativeReclaimCancelled && job.State != nativeReclaimComplete {
			return NativeLNMPReclaimObservation{}, errNativeReclaim
		}
		hold = job.ProtectUntil
	}
	return NativeLNMPReclaimObservation{
		NativeLNMPReclaimResult: NativeLNMPReclaimResult{Site: job.Site, RecoveryPoint: point, ApprovalSHA: approval, State: job.State},
		RecoverySHA:             job.RecoverySHA, TreeSHA: job.TreeSHA, NotBefore: hold,
	}, ctx.Err()
}
