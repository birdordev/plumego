package delivery

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const snapshotPolicyFile = ".snapshot-policy.json"
const snapshotRetiredPrefix = ".snapshot-retired-"

var errSnapshotRepositoryLock = errors.New("snapshot repository policies require a supported filesystem lock")
var errSnapshotQuota = errors.New("snapshot repository quota exhausted")
var errSnapshotCount = fmt.Errorf("%w: snapshot count limit reached", errSnapshotQuota)
var errSnapshotExists = errors.New("snapshot already exists")

type SnapshotRepositoryPolicy struct {
	Version                   int                    `json:"version"`
	MaxBytes                  int64                  `json:"max_bytes"`
	MaxSnapshots              int                    `json:"max_snapshots"`
	RetainDays                int                    `json:"retain_days"`
	RetainLast                int                    `json:"retain_last"`
	RetainWeekly              int                    `json:"retain_weekly,omitempty"`
	RetainMonthly             int                    `json:"retain_monthly,omitempty"`
	RequireVerifiedProtection bool                   `json:"require_verified_protection,omitempty"`
	Protected                 []SnapshotRetentionPin `json:"protected,omitempty"`
}

type SnapshotRetentionPin struct {
	ID             string `json:"id"`
	ManifestSHA256 string `json:"manifest_sha256"`
}

type SnapshotRepositoryUsage struct {
	Policy       *SnapshotRepositoryPolicy `json:"policy,omitempty"`
	Snapshots    int                       `json:"snapshots"`
	Bytes        int64                     `json:"published_bytes"`
	StagedBytes  int64                     `json:"staged_bytes"`
	RetiredBytes int64                     `json:"retired_bytes"`
}

type snapshotRepository struct {
	path   string
	root   *os.Root
	lock   *os.File
	policy *SnapshotRepositoryPolicy
}

func openSnapshotRepository(ctx context.Context, path string) (*snapshotRepository, error) {
	if privateDirectory(path) != nil {
		return nil, errors.New("snapshot repository must be a private directory")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	repo := &snapshotRepository{path: path, root: root}
	if err := repo.prepare(ctx); err != nil {
		return nil, errors.Join(err, repo.closeChecked())
	}
	return repo, nil
}

func (r *snapshotRepository) prepare(ctx context.Context) error {
	if snapshotRepositoryLockSupported {
		if err := r.acquire(ctx); err != nil {
			return err
		}
	}
	return r.loadPolicy()
}

func (r *snapshotRepository) loadPolicy() error {
	if _, err := r.root.Lstat(snapshotPolicyFile); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if !snapshotRepositoryLockSupported {
		return errSnapshotRepositoryLock
	}
	var policy SnapshotRepositoryPolicy
	if err := DecodeFile(filepath.Join(r.path, snapshotPolicyFile), &policy); err != nil {
		return err
	}
	if policy.Version != 1 || policy.MaxBytes < 0 || policy.MaxSnapshots < 0 || policy.MaxSnapshots > 100_000 ||
		policy.RetainDays < 0 || policy.RetainDays > 3650 || policy.RetainLast < 0 ||
		policy.RetainLast > 100_000 || policy.RetainDays > 0 && policy.RetainLast == 0 ||
		!validRetentionCalendar(policy.RetainWeekly, policy.RetainMonthly) ||
		policy.RetainDays == 0 && (policy.RequireVerifiedProtection || policy.RetainWeekly > 0 || policy.RetainMonthly > 0 || len(policy.Protected) > 0) {
		return errors.New("invalid snapshot repository policy")
	}
	slices.SortFunc(policy.Protected, func(a, b SnapshotRetentionPin) int { return strings.Compare(a.ID, b.ID) })
	for i, pin := range policy.Protected {
		if !namePattern.MatchString(pin.ID) || !hexDigestPattern.MatchString(pin.ManifestSHA256) ||
			i > 0 && pin.ID == policy.Protected[i-1].ID {
			return errors.New("invalid snapshot repository retention pin")
		}
	}
	r.policy = &policy
	return nil
}

func (r *snapshotRepository) acquire(ctx context.Context) error {
	lock, err := lockDeliveryFile(ctx, r.root, ".snapshot-repository.lock", errSnapshotRepositoryLock)
	r.lock = lock
	return err
}

func (r *snapshotRepository) closeChecked() error {
	var err error
	if r.lock != nil {
		err = r.lock.Close()
	}
	return errors.Join(err, r.root.Close())
}

type snapshotInventory struct {
	usage     SnapshotRepositoryUsage
	published []string
	retired   []string
}

func (r *snapshotRepository) inventory(ctx context.Context, omitStage string) (snapshotInventory, error) {
	report := snapshotInventory{usage: SnapshotRepositoryUsage{Policy: r.policy}}
	entries, err := fs.ReadDir(r.root.FS(), ".")
	if err != nil {
		return report, err
	}
	var total int64
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		name := entry.Name()
		if !entry.IsDir() || name == omitStage {
			continue
		}
		if !namePattern.MatchString(name) && !strings.HasPrefix(name, ".snapshot-") && !strings.HasPrefix(name, ".delivery-") {
			continue
		}
		payload, exists, err := r.artifactBytes(name)
		if err != nil {
			return report, err
		}
		if err := addRepositoryUsage(&total, payload); err != nil {
			return report, err
		}
		switch {
		case strings.HasPrefix(name, snapshotRetiredPrefix) && hexDigestPattern.MatchString(strings.TrimPrefix(name, snapshotRetiredPrefix)):
			report.usage.RetiredBytes += payload
			report.retired = append(report.retired, name)
		case strings.HasPrefix(name, "."):
			report.usage.StagedBytes += payload
		case exists:
			report.usage.Bytes += payload
			report.usage.Snapshots++
			report.published = append(report.published, name)
		}
	}
	return report, nil
}

func (r *snapshotRepository) artifactBytes(dir string) (int64, bool, error) {
	var size int64
	var found bool
	for _, file := range []string{"payload", "database.sql"} {
		info, err := r.root.Lstat(filepath.Join(dir, file))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxSnapshotBytes {
			return 0, false, errors.New("snapshot repository contains invalid payload")
		}
		found = true
		size += info.Size()
	}
	if !found {
		_, err := r.root.Lstat(filepath.Join(dir, "manifest.json"))
		found = err == nil
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return 0, false, err
		}
	}
	return size, found, nil
}

func (r *snapshotRepository) reserve(ctx context.Context, id, omitStage string) (int64, error) {
	if _, err := r.root.Lstat(id); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return 0, errSnapshotExists
		}
		return 0, err
	}
	if r.policy == nil || r.policy.MaxBytes == 0 && r.policy.MaxSnapshots == 0 {
		return maxSnapshotBytes, nil
	}
	inventory, err := r.inventory(ctx, omitStage)
	if err != nil {
		return 0, err
	}
	used := inventory.usage
	if r.policy.MaxSnapshots > 0 && used.Snapshots >= r.policy.MaxSnapshots {
		return 0, errSnapshotCount
	}
	if r.policy.MaxBytes == 0 {
		return maxSnapshotBytes, nil
	}
	remaining := r.policy.MaxBytes - used.Bytes - used.StagedBytes - used.RetiredBytes
	if remaining <= 0 {
		return 0, errSnapshotQuota
	}
	return min(maxSnapshotBytes, remaining), nil
}

func (r *snapshotRepository) publish(ctx context.Context, stage, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.lock == nil {
		return publishSnapshotDirectory(filepath.Join(r.path, stage), filepath.Join(r.path, id))
	}
	if _, err := r.root.Lstat(id); !errors.Is(err, os.ErrNotExist) {
		return errSnapshotExists
	}
	if err := syncDeliveryDirectory(filepath.Join(r.path, stage)); err != nil {
		return err
	}
	if err := r.root.Rename(stage, id); err != nil {
		return err
	}
	return syncDeliveryDirectory(r.path)
}

func InspectSnapshotRepository(ctx context.Context, path string) (_ SnapshotRepositoryUsage, retErr error) {
	repo, err := openSnapshotRepository(ctx, path)
	if err != nil {
		return SnapshotRepositoryUsage{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	inventory, err := repo.inventory(ctx, "")
	return inventory.usage, err
}

func addRepositoryUsage(total *int64, bytes int64) error {
	if *total > math.MaxInt64-bytes {
		return errors.New("snapshot repository size exceeds supported bound")
	}
	*total += bytes
	return nil
}
