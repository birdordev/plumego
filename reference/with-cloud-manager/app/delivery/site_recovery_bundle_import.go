package delivery

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
)

const siteRecoveryImportPrefix = ".snapshot-site-recovery-"

type recoveryBundleStage struct {
	id   string
	name string
}

// ImportSiteRecoveryBundle 核验已取回的快照并重新登记完整联合恢复点。
func ImportSiteRecoveryBundle(ctx context.Context, repository, backupID, manifestSHA string) (_ SiteRecoveryReceipt, retErr error) {
	if !namePattern.MatchString(backupID) || !hexDigestPattern.MatchString(manifestSHA) {
		return SiteRecoveryReceipt{}, errSiteRecoveryBundle
	}
	repo, err := openRecoveryRepository(ctx, repository)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	body, err := readPrivate(filepath.Join(repo.path, backupID, "manifest.json"), siteRecoveryBundleManifestLimit)
	var approved SnapshotManifest
	if err != nil || sum(body) != manifestSHA || decodeSiteJSON(body, &approved) != nil || approved.Engine != siteRecoveryBundleEngine {
		return SiteRecoveryReceipt{}, errors.Join(errSiteRecoveryBundle, err)
	}
	meta, file, err := openSnapshot(repo.path, backupID)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	if meta != approved || !selfContainedSnapshot(meta) {
		return SiteRecoveryReceipt{}, errSiteRecoveryBundle
	}
	return repo.importRecoveryBundle(ctx, file, meta, manifestSHA)
}

func (r *snapshotRepository) importRecoveryBundle(ctx context.Context, payload io.Reader, meta SnapshotManifest, manifestSHA string) (_ SiteRecoveryReceipt, retErr error) {
	hash := sha256.New()
	stream := io.TeeReader(io.LimitReader(workspaceCopyReader{ctx: ctx, source: payload}, meta.Bytes+1), hash)
	archive := tar.NewReader(stream)
	receipt, err := readRecoveryBundlePoint(archive)
	if err != nil || receipt.Point.bundleSource() != meta.Source ||
		receipt.Point.Database.Manifest.Engine != meta.EngineID || receipt.Point.Database.Manifest.Database != meta.Database {
		return SiteRecoveryReceipt{}, errors.Join(errSiteRecoveryBundle, err)
	}
	if err := r.checkRecoveryBundlePoint(receipt); err != nil {
		return SiteRecoveryReceipt{}, err
	}
	var stages []recoveryBundleStage
	defer func() {
		for _, stage := range stages {
			retErr = errors.Join(retErr, r.root.RemoveAll(stage.name))
		}
	}()
	artifacts := receipt.Point.artifacts()
	for _, artifact := range artifacts {
		if artifact.Manifest.ID == meta.ID {
			return SiteRecoveryReceipt{}, errSiteRecoveryBundle
		}
		// 仓库锁下只清理同一包、同一制品遗留的暂存目录。
		if err := r.root.RemoveAll(recoveryBundleStageName(artifact.Manifest.ID, manifestSHA)); err != nil {
			return SiteRecoveryReceipt{}, err
		}
	}
	for _, artifact := range artifacts {
		stage, err := r.stageRecoveryBundleArtifact(ctx, archive, artifact, manifestSHA)
		if stage.name != "" {
			stages = append(stages, stage)
		}
		if err != nil {
			return SiteRecoveryReceipt{}, err
		}
	}
	if _, err := archive.Next(); err != io.EOF {
		return SiteRecoveryReceipt{}, errors.Join(errSiteRecoveryBundle, err)
	}
	var tail [1]byte
	if _, err := stream.Read(tail[:]); err != io.EOF || hex.EncodeToString(hash.Sum(nil)) != meta.SHA256 {
		return SiteRecoveryReceipt{}, errors.Join(errSiteRecoveryBundle, err)
	}
	if r.policy != nil && r.policy.MaxSnapshots > 0 && len(stages) > 0 {
		inventory, err := r.inventory(ctx, "")
		if err != nil {
			return SiteRecoveryReceipt{}, err
		}
		if len(stages) > r.policy.MaxSnapshots-inventory.usage.Snapshots {
			return SiteRecoveryReceipt{}, errSnapshotQuota
		}
	}
	for _, stage := range stages {
		if err := r.publish(ctx, stage.name, stage.id); err != nil {
			return SiteRecoveryReceipt{}, err
		}
	}
	return r.recordRecoveryPoint(ctx, receipt.Point)
}

func recoveryBundleStageName(id, manifestSHA string) string {
	return siteRecoveryImportPrefix + sum([]byte(id+"\x00"+manifestSHA))
}

func (r *snapshotRepository) checkRecoveryBundlePoint(receipt SiteRecoveryReceipt) (retErr error) {
	root, err := r.recoveryPointRoot(false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	name := receipt.Point.ID + ".json"
	if _, err := root.Lstat(retiredRecoveryPointPrefix + name); !errors.Is(err, os.ErrNotExist) {
		return errors.Join(errSnapshotExists, err)
	}
	if _, err := root.Lstat(name); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	existing, err := readRecoveryPoint(root, name, receipt.Point.ID)
	if err != nil || existing.SHA256 != receipt.SHA256 {
		return errors.Join(errSnapshotExists, err)
	}
	return nil
}

func (r *snapshotRepository) stageRecoveryBundleArtifact(ctx context.Context, archive *tar.Reader, artifact RecoveryArtifact, manifestSHA string) (recoveryBundleStage, error) {
	meta := artifact.Manifest
	var stage recoveryBundleStage
	doc, err := readRecoveryBundleBytes(archive, meta.ID+"/manifest.json")
	if err != nil || !matchesRecoveryArtifactManifest(doc, artifact) {
		return stage, errors.Join(errSiteRecoveryBundle, err)
	}
	header, err := archive.Next()
	if err != nil || !validRecoveryBundleEntry(header, meta.ID+"/payload") || header.Size != meta.Bytes {
		return stage, errors.Join(errSiteRecoveryBundle, err)
	}
	if _, err := r.root.Lstat(meta.ID); err == nil {
		current, err := r.verifiedRecoveryArtifact(ctx, meta.ID)
		if err != nil || current != artifact {
			return stage, errors.Join(errSnapshotExists, err)
		}
		return stage, copyRecoveryBundlePayload(ctx, io.Discard, archive, meta)
	} else if !errors.Is(err, os.ErrNotExist) {
		return stage, err
	}
	limit, err := r.reserve(ctx, meta.ID, "")
	if err != nil {
		return stage, err
	}
	if meta.Bytes > limit {
		return stage, errSnapshotQuota
	}
	name := recoveryBundleStageName(meta.ID, manifestSHA)
	if err := r.root.Mkdir(name, 0700); err != nil {
		return stage, err
	}
	stage = recoveryBundleStage{id: meta.ID, name: name}
	out, err := r.root.OpenFile(filepath.Join(name, "payload"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return stage, err
	}
	if err := errors.Join(copyRecoveryBundlePayload(ctx, out, archive, meta), out.Sync(), out.Close()); err != nil {
		return stage, err
	}
	return stage, writeBundleFile(filepath.Join(r.path, name, "manifest.json"), doc)
}
