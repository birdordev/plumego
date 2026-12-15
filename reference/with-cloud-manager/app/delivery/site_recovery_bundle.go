package delivery

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
)

const siteRecoveryBundleEngine = "site-recovery-bundle"
const siteRecoveryBundlePointEntry = "recovery-point.json"
const siteRecoveryBundleManifestLimit = 64 << 10

var errSiteRecoveryBundle = errors.New("cannot verify the site recovery bundle")

type SiteRecoveryBundleReceipt struct {
	BackupID       string `json:"backup_id"`
	ManifestSHA256 string `json:"manifest_sha256"`
	PointID        string `json:"point_id"`
	PointSHA256    string `json:"point_sha256"`
}

// ExportSiteRecoveryBundle 将活动恢复点及其原始制品封装为一个可转移快照。
func ExportSiteRecoveryBundle(ctx context.Context, repository, pointID, pointSHA, backupID string) (_ SiteRecoveryBundleReceipt, retErr error) {
	repo, err := openRecoveryRepository(ctx, repository)
	if err != nil {
		return SiteRecoveryBundleReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	receipt, err := repo.lookupRecoveryPoint(pointID, pointSHA)
	if err != nil {
		return SiteRecoveryBundleReceipt{}, err
	}
	if _, err := repo.exportSiteRecoveryBundle(ctx, receipt, backupID); err != nil {
		return SiteRecoveryBundleReceipt{}, err
	}
	manifest, err := readPrivate(filepath.Join(repo.path, backupID, "manifest.json"), siteRecoveryBundleManifestLimit)
	if err != nil {
		return SiteRecoveryBundleReceipt{}, err
	}
	return SiteRecoveryBundleReceipt{BackupID: backupID, ManifestSHA256: sum(manifest), PointID: pointID, PointSHA256: pointSHA}, nil
}

func (r *snapshotRepository) exportSiteRecoveryBundle(ctx context.Context, receipt SiteRecoveryReceipt, backupID string) (SnapshotManifest, error) {
	body, err := json.Marshal(receipt.Point)
	if err != nil || sum(body) != receipt.SHA256 {
		return SnapshotManifest{}, errors.Join(errSiteRecoveryBundle, err)
	}
	db := receipt.Point.Database.Manifest
	meta := SnapshotManifest{ID: backupID, Engine: siteRecoveryBundleEngine, Source: receipt.Point.bundleSource(),
		EngineID: db.Engine, Database: db.Database}
	return r.writeSnapshot(ctx, meta, func(out io.Writer) error {
		return r.writeRecoveryBundle(ctx, out, receipt.Point, body)
	})
}

func (p SiteRecoveryPoint) bundleSource() string {
	if p.NativeLNMP != nil {
		return p.NativeLNMP.Name
	}
	return p.Application.Name
}

func (r *snapshotRepository) writeRecoveryBundle(ctx context.Context, dst io.Writer, point SiteRecoveryPoint, raw []byte) (retErr error) {
	archive := tar.NewWriter(dst)
	defer func() { retErr = errors.Join(retErr, archive.Close()) }()
	if err := writeRecoveryBundleBytes(archive, siteRecoveryBundlePointEntry, raw); err != nil {
		return err
	}
	for _, artifact := range point.artifacts() {
		if err := r.writeRecoveryBundleArtifact(ctx, archive, artifact); err != nil {
			return err
		}
	}
	return nil
}

func writeRecoveryBundleBytes(archive *tar.Writer, name string, raw []byte) error {
	if err := archive.WriteHeader(&tar.Header{Name: name, Size: int64(len(raw)), Mode: 0600}); err != nil {
		return err
	}
	_, err := archive.Write(raw)
	return err
}

func (r *snapshotRepository) writeRecoveryBundleArtifact(ctx context.Context, archive *tar.Writer, artifact RecoveryArtifact) (retErr error) {
	id := artifact.Manifest.ID
	meta, file, err := openSnapshot(r.path, id)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	manifest, err := readPrivate(filepath.Join(r.path, id, "manifest.json"), siteRecoveryBundleManifestLimit)
	if err != nil || meta != artifact.Manifest || !matchesRecoveryArtifactManifest(manifest, artifact) {
		return errors.Join(errSiteRecoveryBundle, err)
	}
	if err := writeRecoveryBundleBytes(archive, id+"/manifest.json", manifest); err != nil {
		return err
	}
	if err := archive.WriteHeader(&tar.Header{Name: id + "/payload", Size: meta.Bytes, Mode: 0600}); err != nil {
		return err
	}
	return copyRecoveryBundlePayload(ctx, archive, file, meta)
}

func matchesRecoveryArtifactManifest(body []byte, expected RecoveryArtifact) bool {
	var meta SnapshotManifest
	return sum(body) == expected.ManifestSHA256 && decodeSiteJSON(body, &meta) == nil && meta == expected.Manifest
}

func copyRecoveryBundlePayload(ctx context.Context, dst io.Writer, source io.Reader, meta SnapshotManifest) error {
	hash := sha256.New()
	reader := workspaceCopyReader{ctx: ctx, source: source}
	written, err := io.Copy(io.MultiWriter(dst, hash), io.LimitReader(reader, meta.Bytes+1))
	if err != nil || written != meta.Bytes || hex.EncodeToString(hash.Sum(nil)) != meta.SHA256 {
		return errors.Join(errSiteRecoveryBundle, err)
	}
	return ctx.Err()
}

func readRecoveryBundlePoint(archive *tar.Reader) (SiteRecoveryReceipt, error) {
	body, err := readRecoveryBundleBytes(archive, siteRecoveryBundlePointEntry)
	var point SiteRecoveryPoint
	if err != nil || decodeSiteJSON(body, &point) != nil || !point.valid() {
		return SiteRecoveryReceipt{}, errors.Join(errSiteRecoveryBundle, err)
	}
	canonical, err := json.Marshal(point)
	if err != nil || !bytes.Equal(body, canonical) {
		return SiteRecoveryReceipt{}, errors.Join(errSiteRecoveryBundle, err)
	}
	return SiteRecoveryReceipt{Point: point, SHA256: sum(body)}, nil
}

func readRecoveryBundleBytes(archive *tar.Reader, name string) ([]byte, error) {
	entry, err := archive.Next()
	if err != nil || !validRecoveryBundleEntry(entry, name) || entry.Size < 1 || entry.Size > siteRecoveryBundleManifestLimit {
		return nil, errors.Join(errSiteRecoveryBundle, err)
	}
	return io.ReadAll(archive)
}

func validRecoveryBundleEntry(entry *tar.Header, name string) bool {
	return entry.Typeflag == tar.TypeReg && entry.Name == name && entry.Linkname == "" && len(entry.PAXRecords) == 0
}
