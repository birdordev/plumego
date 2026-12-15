package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const ProjectDataRestore = "restore-data"

// ProjectDataRestorePlan 绑定已核验的快照、隔离目标和恢复参考时间。
type ProjectDataRestorePlan struct {
	Project        string                    `json:"project"`
	HostSHA        string                    `json:"host_sha256"`
	Policy         ProjectDataBackupPolicy   `json:"policy"`
	DestinationSHA string                    `json:"destination_sha256"`
	Snapshot       ProjectDataBackupEvidence `json:"snapshot"`
	SnapshotAt     time.Time                 `json:"snapshot_at"`
	ReferenceAt    time.Time                 `json:"reference_at"`
	Bundle         string                    `json:"bundle"`
	SHA256         string                    `json:"sha256"`
}

// Valid 校验恢复范围和完整计划摘要。
func (p ProjectDataRestorePlan) Valid() bool {
	digest, err := p.fingerprint()
	return err == nil && ValidNativeProjectName(p.Project) && hexDigestPattern.MatchString(p.HostSHA) && p.Policy.Valid() &&
		hexDigestPattern.MatchString(p.DestinationSHA) && p.Snapshot.Valid() && namePattern.MatchString(p.Bundle) &&
		!p.SnapshotAt.IsZero() && !p.ReferenceAt.Before(p.SnapshotAt) && p.SHA256 == digest
}

func (p ProjectDataRestorePlan) fingerprint() (string, error) {
	p.SHA256 = ""
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return sum(raw), nil
}

// ProjectDataRestoreBundle 为同一操作生成固定的隔离目录名。
func ProjectDataRestoreBundle(operation string) string {
	return "project-restore-" + sum([]byte(operation))[:40]
}

type projectDataRestoreSite struct {
	registry, repository, destination string
}

func (s projectDataRestoreSite) roots() (*os.Root, *os.Root, error) {
	if err := verifyNativeReclaimOwnedPath(s.registry); err != nil {
		return nil, nil, err
	}
	registry, err := os.OpenRoot(s.registry)
	if err != nil {
		return nil, nil, err
	}
	units, err := os.OpenRoot(systemUnitDirectory)
	if err != nil {
		return nil, nil, errors.Join(err, registry.Close())
	}
	return registry, units, nil
}

func (s projectDataRestoreSite) scope(ctx context.Context, registry, units *os.Root, project string) (nativeRelease, ProjectDataBackupPolicy, string, error) {
	n, policy, err := projectDataProtectionScope(ctx, registry, units, project, s.repository)
	if err != nil {
		return n, policy, "", err
	}
	if err := verifyNativeReclaimOwnedPath(s.destination); err != nil {
		return n, policy, "", err
	}
	if !disjointSnapshotLocations(s.destination, s.repository) || !disjointSnapshotLocations(s.destination, s.registry) ||
		!disjointSnapshotLocations(s.destination, n.Configuration.Data) {
		return n, policy, "", ErrProjectReleaseIneligible
	}
	id := projectDataIdentity(s.destination)
	if id == "" {
		return n, policy, "", ErrProjectReleaseIneligible
	}
	return n, policy, sum([]byte(s.destination + "\x00" + id)), nil
}

// DescribeProjectDataRestore 允许从已回收的原项目空间恢复到站点隔离目录。
func DescribeProjectDataRestore(ctx context.Context, registry, repository, destination, project string) (_ ProjectReleaseDescriptor, _ ProjectDataBackupPolicy, _ string, retErr error) {
	var descriptor ProjectReleaseDescriptor
	var policy ProjectDataBackupPolicy
	if !ValidNativeProjectName(project) {
		return descriptor, policy, "", ErrProjectReleaseIneligible
	}
	site := projectDataRestoreSite{registry: registry, repository: repository, destination: destination}
	r, units, err := site.roots()
	if err != nil {
		return descriptor, policy, "", err
	}
	defer func() { retErr = errors.Join(retErr, units.Close(), r.Close()) }()
	n, policy, target, err := site.scope(ctx, r, units, project)
	return n.descriptor(), policy, target, err
}

// PlanProjectDataRestore 完整验证快照并绑定确定的恢复目标。
func PlanProjectDataRestore(ctx context.Context, registry, repository, destination, operation, project string,
	snapshot ProjectDataBackupEvidence, reference time.Time,
) (_ ProjectDataRestorePlan, retErr error) {
	var plan ProjectDataRestorePlan
	if !identifier(operation) || !snapshot.Valid() || reference.IsZero() || reference.After(time.Now()) {
		return plan, ErrProjectReleaseIneligible
	}
	descriptor, policy, target, err := DescribeProjectDataRestore(ctx, registry, repository, destination, project)
	if err != nil {
		return plan, err
	}
	plan = ProjectDataRestorePlan{Project: project, HostSHA: descriptor.HostSHA256, Policy: policy, DestinationSHA: target,
		Snapshot: snapshot, ReferenceAt: reference.UTC(), Bundle: ProjectDataRestoreBundle(operation)}
	repo, err := openRecoveryRepository(ctx, repository)
	if err != nil {
		return plan, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	meta, err := repo.verifyProjectDataRestoreSnapshot(ctx, plan)
	if err != nil {
		return plan, err
	}
	if _, err := os.Lstat(filepath.Join(destination, plan.Bundle)); !errors.Is(err, os.ErrNotExist) {
		return plan, errors.Join(ErrProjectReleaseIneligible, err)
	}
	plan.SnapshotAt = meta.CreatedAt.UTC()
	plan.SHA256, err = plan.fingerprint()
	if err != nil || !plan.Valid() {
		return plan, errors.Join(ErrProjectReleaseIneligible, err)
	}
	return plan, nil
}

func (r *snapshotRepository) verifyProjectDataRestoreSnapshot(ctx context.Context, plan ProjectDataRestorePlan) (SnapshotManifest, error) {
	info, err := r.root.Stat(".")
	if err != nil {
		return SnapshotManifest{}, err
	}
	id, _ := workspaceRangeStat(info)
	if id == "" || sum([]byte(r.path+"\x00"+sum([]byte(id)))) != plan.Policy.RepositorySHA {
		return SnapshotManifest{}, ErrProjectReleaseIneligible
	}
	artifact, err := r.verifiedRecoveryArtifact(ctx, plan.Snapshot.ID)
	if err != nil || artifact.ManifestSHA256 != plan.Snapshot.ManifestSHA256 ||
		artifact.Manifest.Engine != projectDataSnapshotEngine || artifact.Manifest.Source != plan.Project ||
		artifact.Manifest.EngineID != plan.HostSHA || artifact.Manifest.SHA256 != plan.Snapshot.PayloadSHA256 ||
		artifact.Manifest.Bytes != plan.Snapshot.Bytes || !plan.SnapshotAt.IsZero() && !plan.SnapshotAt.Equal(artifact.Manifest.CreatedAt) {
		return SnapshotManifest{}, errors.Join(ErrProjectReleaseIneligible, err)
	}
	return artifact.Manifest, nil
}
