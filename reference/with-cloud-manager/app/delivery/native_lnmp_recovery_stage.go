package delivery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// StageNativeLNMPRecoveryPoint verifies every artifact while writing a private recovery directory.
func StageNativeLNMPRecoveryPoint(ctx context.Context, repository, id, fingerprint, destination string) (_ SiteRecoveryReceipt, retErr error) {
	return stageNativeRecovery(ctx, repository, id, fingerprint, destination, nil)
}

type nativeWebsiteExtractor func(io.Reader, *os.Root) error

func stageNativeRecovery(ctx context.Context, repository, id, fingerprint, destination string, extract nativeWebsiteExtractor) (_ SiteRecoveryReceipt, retErr error) {
	parent := filepath.Dir(destination)
	if !safeAbsolute(destination) || !namePattern.MatchString(filepath.Base(destination)) || privateDirectory(parent) != nil {
		return SiteRecoveryReceipt{}, errNativeLNMPRecovery
	}
	realRepository, repoErr := filepath.EvalSymlinks(repository)
	realParent, parentErr := filepath.EvalSymlinks(parent)
	target := filepath.Join(realParent, filepath.Base(destination))
	if repoErr != nil || parentErr != nil || !disjointSnapshotLocations(realRepository, target) {
		return SiteRecoveryReceipt{}, errors.Join(errNativeLNMPRecovery, repoErr, parentErr)
	}
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		return SiteRecoveryReceipt{}, errors.Join(errSnapshotExists, err)
	}
	repo, err := openRecoveryRepository(ctx, repository)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	receipt, err := repo.lookupRecoveryPoint(id, fingerprint)
	if err != nil || receipt.Point.NativeLNMP == nil {
		return SiteRecoveryReceipt{}, errors.Join(errNativeLNMPRecovery, err)
	}
	stage, err := os.MkdirTemp(parent, ".native-recovery-")
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(stage)) }()
	point := receipt.Point
	if err := repo.streamNativeRecoveryArtifact(ctx, point.NativeLNMP.Configuration, func(src io.Reader) error {
		body, err := io.ReadAll(io.LimitReader(src, 1<<20+1))
		if err != nil || len(body) > 1<<20 {
			return errors.Join(errNativeLNMPRecovery, err)
		}
		if err := point.verifyNativeConfiguration(body, target); err != nil {
			return err
		}
		return writeNativeRecoveryFile(filepath.Join(stage, "configuration.json"), bytes.NewReader(body))
	}); err != nil {
		return SiteRecoveryReceipt{}, err
	}
	if err := repo.streamNativeRecoveryArtifact(ctx, point.Database, func(src io.Reader) error {
		return writeNativeRecoveryFile(filepath.Join(stage, "database.sql"), src)
	}); err != nil {
		return SiteRecoveryReceipt{}, err
	}
	if err := repo.streamNativeRecoveryArtifact(ctx, point.Files, func(src io.Reader) error {
		path := filepath.Join(stage, "website")
		if err := os.Mkdir(path, 0700); err != nil {
			return err
		}
		root, err := os.OpenRoot(path)
		if err != nil {
			return err
		}
		if extract != nil {
			return errors.Join(extract(src, root), root.Close())
		}
		restoreErr := extractSnapshotTree(ctx, root, src, validSitePath)
		if err := errors.Join(restoreErr, root.Close()); err != nil {
			return err
		}
		return filepath.WalkDir(path, func(dir string, entry os.DirEntry, err error) error {
			if err != nil || !entry.IsDir() {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			return syncDeliveryDirectory(dir)
		})
	}); err != nil {
		return SiteRecoveryReceipt{}, err
	}
	report, err := json.Marshal(receipt)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	if err := writeBundleFile(filepath.Join(stage, "recovery-receipt.json"), report); err != nil {
		return SiteRecoveryReceipt{}, err
	}
	if err := ctx.Err(); err != nil {
		return SiteRecoveryReceipt{}, err
	}
	if err := publishSnapshotDirectory(stage, destination); err != nil {
		return SiteRecoveryReceipt{}, err
	}
	return receipt, nil
}

func (point SiteRecoveryPoint) verifyNativeConfiguration(body []byte, destination string) error {
	var config nativeLNMPRecoveryConfiguration
	if err := decodeSiteJSON(body, &config); err != nil {
		return err
	}
	native, site := point.NativeLNMP, config.Profile
	if site.Name != native.Name || site.Version != native.Version || site.WebPort != point.SourcePort ||
		site.Database != point.Database.Manifest.Database || site.MySQL.SHA256 != native.MySQLSHA256 ||
		sum([]byte(config.Receipt)) != native.ReleaseSHA256 {
		return errNativeLNMPRecovery
	}
	for _, source := range []string{site.Config, site.Content, site.MySQLData, site.Password} {
		if !safeAbsolute(source) || !disjointSnapshotLocations(source, destination) {
			return errors.New("native recovery destination overlaps the original installation")
		}
	}
	var receipt NativeLNMPReceipt
	if err := decodeSiteJSON([]byte(config.Receipt), &receipt); err != nil || receipt.Name != site.Name ||
		receipt.Version != site.Version || receipt.HealthURL != nativeLNMPHealthURL(site.WebPort) ||
		len(receipt.Files) == 0 || len(receipt.Files) != len(config.Files) {
		return errors.Join(errNativeLNMPRecovery, err)
	}
	for name, file := range config.Files {
		if receipt.Files[name] != sum([]byte(file)) {
			return errNativeLNMPRecovery
		}
	}
	return nil
}

func (r *snapshotRepository) streamNativeRecoveryArtifact(ctx context.Context, artifact RecoveryArtifact, consume func(io.Reader) error) (retErr error) {
	id := artifact.Manifest.ID
	raw, err := readPrivate(filepath.Join(r.path, id, "manifest.json"), 64<<10)
	if err != nil || sum(raw) != artifact.ManifestSHA256 {
		return errors.Join(errNativeLNMPRecovery, err)
	}
	meta, file, err := openSnapshot(r.path, id)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	if meta != artifact.Manifest {
		return errNativeLNMPRecovery
	}
	digest := sha256.New()
	hash := &snapshotWriter{ctx: ctx, dst: digest, limit: meta.Bytes}
	stream := io.TeeReader(io.LimitReader(file, meta.Bytes+1), hash)
	if err := consume(stream); err != nil {
		return err
	}
	if _, err := io.Copy(io.Discard, stream); err != nil {
		return err
	}
	if hash.written != meta.Bytes || hex.EncodeToString(digest.Sum(nil)) != meta.SHA256 {
		return errNativeLNMPRecovery
	}
	return nil
}

func writeNativeRecoveryFile(path string, src io.Reader) error {
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, src); err != nil {
		return errors.Join(err, out.Close())
	}
	return errors.Join(out.Sync(), out.Close())
}
