package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"
)

const recoveryPointDirectory = ".site-recovery-points"
const retiredRecoveryPointPrefix = ".retired-"

func openRecoveryRepository(ctx context.Context, path string) (*snapshotRepository, error) {
	if !snapshotRepositoryLockSupported {
		return nil, errors.ErrUnsupported
	}
	return openSnapshotRepository(ctx, path)
}

func (r *snapshotRepository) verifiedRecoveryArtifact(ctx context.Context, id string) (RecoveryArtifact, error) {
	entry, ok := r.retentionCandidate(id)
	if !ok || entry.legacy || !r.verifyRetentionCandidate(ctx, entry) {
		return RecoveryArtifact{}, errSiteRecoveryPoint
	}
	return RecoveryArtifact{Manifest: entry.manifest, ManifestSHA256: entry.entry.ManifestSHA256}, nil
}

func (r *snapshotRepository) recoveryPointRoot(create bool) (*os.Root, error) {
	if create {
		if err := r.root.Mkdir(recoveryPointDirectory, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	if _, err := r.root.Lstat(recoveryPointDirectory); err != nil {
		return nil, err
	}
	return openFileDestination(r.root, recoveryPointDirectory+"/point.json")
}

func (r *snapshotRepository) recordRecoveryPoint(ctx context.Context, point SiteRecoveryPoint) (_ SiteRecoveryReceipt, retErr error) {
	root, err := r.recoveryPointRoot(true)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	name := point.ID + ".json"
	if _, err := root.Lstat(retiredRecoveryPointPrefix + name); !errors.Is(err, os.ErrNotExist) {
		return SiteRecoveryReceipt{}, errSnapshotExists
	}
	body, err := json.Marshal(point)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	fingerprint := sum(body)
	if err := ctx.Err(); err != nil {
		return SiteRecoveryReceipt{}, err
	}
	if err := publishSiteContent(root, name, body); err != nil {
		existing, readErr := readSiteDestination(root, name)
		if readErr != nil || sum(existing) != fingerprint {
			return SiteRecoveryReceipt{}, errors.Join(errSnapshotExists, err)
		}
	}
	if err := errors.Join(syncWorkspaceFolder(root), syncWorkspaceFolder(r.root)); err != nil {
		return SiteRecoveryReceipt{}, err
	}
	return SiteRecoveryReceipt{Point: point, SHA256: fingerprint}, nil
}

func readRecoveryPoint(root *os.Root, name, id string) (SiteRecoveryReceipt, error) {
	body, err := readSiteDestination(root, name)
	var point SiteRecoveryPoint
	if err != nil || decodeSiteJSON(body, &point) != nil || point.ID != id || !point.valid() {
		return SiteRecoveryReceipt{}, errSiteRecoveryPoint
	}
	return SiteRecoveryReceipt{Point: point, SHA256: sum(body)}, nil
}

func VerifySiteRecoveryPoint(ctx context.Context, repository, id, fingerprint string) (_ SiteRecoveryReceipt, retErr error) {
	repo, err := openRecoveryRepository(ctx, repository)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	return repo.verifyRecoveryPoint(ctx, id, fingerprint)
}

func (r *snapshotRepository) verifyRecoveryPoint(ctx context.Context, id, fingerprint string) (SiteRecoveryReceipt, error) {
	receipt, err := r.lookupRecoveryPoint(id, fingerprint)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	for _, expected := range receipt.Point.artifacts() {
		current, err := r.verifiedRecoveryArtifact(ctx, expected.Manifest.ID)
		if err != nil || current.ManifestSHA256 != expected.ManifestSHA256 ||
			current.Manifest.SHA256 != expected.Manifest.SHA256 {
			return SiteRecoveryReceipt{}, errSiteRecoveryPoint
		}
	}
	return receipt, nil
}

func (r *snapshotRepository) lookupRecoveryPoint(id, fingerprint string) (SiteRecoveryReceipt, error) {
	return r.lookupRecoveryPointRecord(id, fingerprint, false)
}

func (r *snapshotRepository) lookupRecoveryPointRecord(id, fingerprint string, allowRetired bool) (_ SiteRecoveryReceipt, retErr error) {
	if !namePattern.MatchString(id) || !hexDigestPattern.MatchString(fingerprint) {
		return SiteRecoveryReceipt{}, errSiteRecoveryPoint
	}
	root, err := r.recoveryPointRoot(false)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	name := id + ".json"
	if allowRetired {
		if _, err := root.Lstat(name); errors.Is(err, os.ErrNotExist) {
			name = retiredRecoveryPointPrefix + name
		} else if err != nil {
			return SiteRecoveryReceipt{}, err
		}
	}
	receipt, err := readRecoveryPoint(root, name, id)
	if err != nil || receipt.SHA256 != fingerprint {
		return SiteRecoveryReceipt{}, errors.Join(errSiteRecoveryPoint, err)
	}
	return receipt, nil
}

func RetireSiteRecoveryPoint(ctx context.Context, repository, id, fingerprint string) (_ SiteRecoveryReceipt, retErr error) {
	if !namePattern.MatchString(id) || !hexDigestPattern.MatchString(fingerprint) {
		return SiteRecoveryReceipt{}, errSiteRecoveryPoint
	}
	repo, err := openRecoveryRepository(ctx, repository)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	root, err := repo.recoveryPointRoot(false)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	until, err := readRecoveryPointHold(root, id, fingerprint)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	if until.After(time.Now()) {
		return SiteRecoveryReceipt{}, ErrRecoveryPointHeld
	}
	job, err := readNativeReclaimJob(root, id)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return SiteRecoveryReceipt{}, err
	}
	if err == nil && (job.State == nativeReclaimScheduled || job.State == nativeReclaimPurging) {
		return SiteRecoveryReceipt{}, ErrRecoveryPointHeld
	}
	active := id + ".json"
	retired := retiredRecoveryPointPrefix + active
	if _, err := root.Lstat(retired); err == nil {
		receipt, err := readRecoveryPoint(root, retired, id)
		if err != nil || receipt.SHA256 != fingerprint {
			return SiteRecoveryReceipt{}, errSiteRecoveryPoint
		}
		return receipt, syncWorkspaceFolder(root)
	} else if !errors.Is(err, os.ErrNotExist) {
		return SiteRecoveryReceipt{}, err
	}
	receipt, err := readRecoveryPoint(root, active, id)
	if err != nil || receipt.SHA256 != fingerprint {
		return SiteRecoveryReceipt{}, errSiteRecoveryPoint
	}
	if err := ctx.Err(); err != nil {
		return SiteRecoveryReceipt{}, err
	}
	if err := root.Rename(active, retired); err != nil {
		return SiteRecoveryReceipt{}, err
	}
	return receipt, syncWorkspaceFolder(root)
}

func (r *snapshotRepository) protectedRecoveryArtifacts(ctx context.Context) (_ []SnapshotRetentionPin, retErr error) {
	root, err := r.recoveryPointRoot(false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	file, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	entries, err := file.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	var pinned []SnapshotRetentionPin
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := entry.Name()
		if strings.HasPrefix(name, projectDataPinPrefix) {
			pin, err := readProjectDataPin(root, name)
			if err != nil {
				return nil, err
			}
			pinned = append(pinned, pin)
			continue
		}
		if strings.HasPrefix(name, ".") {
			continue
		}
		id, suffix := strings.CutSuffix(name, ".json")
		if !suffix || !namePattern.MatchString(id) {
			return nil, errSiteRecoveryPoint
		}
		receipt, err := readRecoveryPoint(root, name, id)
		if err != nil {
			return nil, err
		}
		for _, artifact := range receipt.Point.artifacts() {
			pinned = append(pinned, SnapshotRetentionPin{ID: artifact.Manifest.ID, ManifestSHA256: artifact.ManifestSHA256})
		}
	}
	return sortedProtectionPins(pinned), nil
}
