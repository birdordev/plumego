package delivery

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// ExecuteProjectDataBackup 仅在站点批准的目录树和退役现场仍然匹配时创建快照。
func ExecuteProjectDataBackup(ctx context.Context, registryPath, repository, id string, target ProjectReleaseDescriptor,
	policy ProjectDataBackupPolicy, treeSHA, approved string, execute bool, authorize func(context.Context) error,
) (_ *ProjectDataBackupEvidence, _ bool, retErr error) {
	snapshot := ProjectDataSnapshotID(id)
	intent := ProjectDataBackupIntent(target, policy, treeSHA, snapshot)
	if !identifier(id) || !target.Valid() || !policy.Valid() || !hexDigestPattern.MatchString(treeSHA) || approved != intent.SHA256 {
		return nil, false, restorePhase("plan", errProjectRelease)
	}
	if err := privateDirectory(registryPath); err != nil {
		return nil, false, restorePhase("registry", err)
	}
	registry, err := os.OpenRoot(registryPath)
	if err != nil {
		return nil, false, restorePhase("registry", err)
	}
	defer func() { retErr = errors.Join(retErr, registry.Close()) }()
	journal, lock, err := lockDeliveryDirectory(ctx, filepath.Join(registryPath, projectHistoryPath(registryPath, target.Name)), errProjectRelease)
	if err != nil {
		return nil, false, restorePhase("journal", err)
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), journal.Close()) }()
	repo, err := openSnapshotRepository(ctx, repository)
	if err != nil {
		return nil, false, restorePhase("repository", err)
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	current, err := repo.root.Stat(".")
	if err != nil {
		return nil, false, restorePhase("repository", err)
	}
	idOnDisk, _ := workspaceRangeStat(current)
	if idOnDisk == "" || sum([]byte(repository+"\x00"+sum([]byte(idOnDisk)))) != policy.RepositorySHA {
		return nil, false, restorePhase("repository", ErrProjectReleaseIneligible)
	}
	if _, err := repo.root.Lstat(snapshot); err == nil {
		evidence, err := repo.projectDataEvidence(ctx, intent, target.HostSHA256, snapshot)
		return evidence, false, restorePhase("readback", err)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, false, restorePhase("repository", err)
	}
	if !execute {
		return nil, false, nil
	}
	if authorize == nil {
		return nil, false, restorePhase("authorization", ErrProjectReleaseIneligible)
	}
	units, err := os.OpenRoot(systemUnitDirectory)
	if err != nil {
		return nil, false, restorePhase("unit_directory", err)
	}
	defer func() { retErr = errors.Join(retErr, units.Close()) }()
	verify := func() (nativeRelease, error) {
		n, current, err := projectDataBackupScope(ctx, registry, units, target.Name, repository)
		if err != nil || current != policy || n.descriptor() != target {
			return n, errors.Join(ErrProjectReleaseIneligible, err)
		}
		tree, err := n.projectDataTree(ctx)
		if err != nil || tree != treeSHA {
			return n, errors.Join(ErrProjectReleaseIneligible, err)
		}
		return n, nil
	}
	if _, err := verify(); err != nil {
		return nil, false, restorePhase("baseline", err)
	}
	if err := authorize(ctx); err != nil {
		return nil, false, restorePhase("authorization", err)
	}
	n, err := verify()
	if err != nil {
		return nil, false, restorePhase("baseline", err)
	}
	meta := SnapshotManifest{ID: snapshot, Engine: projectDataSnapshotEngine, Source: n.Name, EngineID: target.HostSHA256, ProjectDataIntentSHA256: intent.SHA256, ProjectDataTreeSHA256: treeSHA}
	_, err = repo.writeSnapshot(ctx, meta, func(out io.Writer) error {
		if err := n.writeProjectDataTree(ctx, out); err != nil {
			return err
		}
		_, err := verify()
		return err
	})
	if err != nil {
		return nil, true, restorePhase("capture", err)
	}
	evidence, err := repo.projectDataEvidence(ctx, intent, target.HostSHA256, snapshot)
	return evidence, true, restorePhase("readback", err)
}

func (repo *snapshotRepository) projectDataEvidence(ctx context.Context, intent ProjectReleaseIntent, host, snapshot string) (*ProjectDataBackupEvidence, error) {
	proof, err := repo.verifiedRecoveryArtifact(ctx, snapshot)
	if err != nil || proof.Manifest.Source != intent.Name ||
		proof.Manifest.Engine != projectDataSnapshotEngine || proof.Manifest.EngineID != host || proof.Manifest.ProjectDataIntentSHA256 != intent.SHA256 {
		return nil, errors.Join(errProjectRelease, err)
	}
	return &ProjectDataBackupEvidence{ID: snapshot, Bytes: proof.Manifest.Bytes, ManifestSHA256: proof.ManifestSHA256,
		PayloadSHA256: proof.Manifest.SHA256}, nil
}

// StageProjectDataRestore 校验已登记快照摘要，并将数据恢复至新的私有目录。
func StageProjectDataRestore(ctx context.Context, repository, project, snapshot, digest, destination string) (_ SnapshotManifest, retErr error) {
	if !ValidNativeProjectName(project) || !namePattern.MatchString(snapshot) || !hexDigestPattern.MatchString(digest) || !safeAbsolute(destination) ||
		!disjointSnapshotLocations(repository, destination) {
		return SnapshotManifest{}, ErrProjectReleaseIneligible
	}
	if err := verifyNativeReclaimOwnedPath(repository); err != nil {
		return SnapshotManifest{}, err
	}
	if err := verifyNativeReclaimOwnedPath(filepath.Dir(destination)); err != nil {
		return SnapshotManifest{}, err
	}
	if err := privateDirectory(filepath.Dir(destination)); err != nil {
		return SnapshotManifest{}, err
	}
	repo, err := openSnapshotRepository(ctx, repository)
	if err != nil {
		return SnapshotManifest{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	entry, ok := repo.retentionCandidate(snapshot)
	if !ok || entry.legacy || entry.entry.ManifestSHA256 != digest || entry.manifest.Engine != projectDataSnapshotEngine ||
		entry.manifest.Source != project {
		return SnapshotManifest{}, ErrProjectReleaseIneligible
	}
	err = restoreFileSnapshot(ctx, repository, snapshot, destination, validProjectDataPath,
		func(meta SnapshotManifest) bool { return meta == entry.manifest },
		func() error { return ctx.Err() })
	return entry.manifest, err
}
