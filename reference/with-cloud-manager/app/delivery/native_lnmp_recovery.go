package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const nativeLNMPConfigEngine = "native-lnmp-config"
const nativeLNMPMySQLEngine = "native-mysql"

var errNativeLNMPRecovery = errors.New("cannot verify the native LNMP recovery point")

type NativeLNMPRecoveryProfile struct {
	ID            string                  `json:"id"`
	Repository    string                  `json:"repository"`
	Release       NativeLNMPReleaseBundle `json:"release"`
	Client        NativeLNMPBinary        `json:"mysql_client"`
	Dump          NativeLNMPBinary        `json:"mysqldump"`
	AdminPassword string                  `json:"admin_password_file"`
}

type NativeLNMPRecoverySource struct {
	Name          string           `json:"name"`
	Version       string           `json:"version"`
	HostSHA256    string           `json:"host_sha256"`
	ReleaseSHA256 string           `json:"release_sha256"`
	MySQLSHA256   string           `json:"mysql_sha256"`
	Configuration RecoveryArtifact `json:"configuration"`
}

type nativeLNMPRecoveryConfiguration struct {
	Profile NativeLNMPProfile `json:"profile"`
	Receipt string            `json:"release_receipt"`
	Files   map[string]string `json:"files"`
}

func (p SiteRecoveryPoint) validNativeLNMP() bool {
	n := p.NativeLNMP
	if n == nil || p.Application != (Application{}) || p.ComposeSHA256 != "" ||
		!namePattern.MatchString(n.Name) || !versionPattern.MatchString(n.Version) ||
		!hexDigestPattern.MatchString(n.HostSHA256) || !hexDigestPattern.MatchString(n.ReleaseSHA256) ||
		!hexDigestPattern.MatchString(n.MySQLSHA256) {
		return false
	}
	files, db, config := p.Files.Manifest, p.Database.Manifest, n.Configuration.Manifest
	return files.Engine == "website-files" && db.Engine == nativeLNMPMySQLEngine && config.Engine == nativeLNMPConfigEngine &&
		config.EngineID == n.HostSHA256 && validNativeMySQLUUID(db.EngineID) && sqlNamePattern.MatchString(db.Database) &&
		files.ID != db.ID && files.ID != config.ID && db.ID != config.ID &&
		p.validRecoveryArtifact(p.Files, n.Name) && p.validRecoveryArtifact(p.Database, n.Name) &&
		p.validRecoveryArtifact(n.Configuration, n.Name)
}

func RecordNativeLNMPRecoveryPoint(ctx context.Context, profile string) (_ SiteRecoveryReceipt, retErr error) {
	var input NativeLNMPRecoveryProfile
	if err := DecodeFile(profile, &input); err != nil {
		return SiteRecoveryReceipt{}, err
	}
	if runtime.GOOS != "linux" || os.Geteuid() != 0 || !namePattern.MatchString(input.ID) {
		return SiteRecoveryReceipt{}, errNativeLNMPRecovery
	}
	ctx, cancel := context.WithTimeout(ctx, time.Hour)
	defer cancel()
	repo, err := openRecoveryRepository(ctx, input.Repository)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	units, lock, err := openLNMPSystemUnits(ctx)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), units.Close()) }()
	site, _, err := input.Release.inspect()
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	host, err := ServiceHostIdentity()
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	native := NativeLNMPRecoverySource{Name: site.Name, Version: site.Version, HostSHA256: host,
		ReleaseSHA256: input.Release.SHA256, MySQLSHA256: site.MySQL.SHA256}
	replay, existing, err := repo.nativeRecoveryReplay(ctx, input.ID, native)
	if err != nil || existing {
		return replay, err
	}
	if err := input.verifyLocations(site); err != nil {
		return SiteRecoveryReceipt{}, err
	}
	release, err := input.Release.load(ctx)
	if err != nil {
		return SiteRecoveryReceipt{}, err
	}
	if err := release.verifyActive(ctx, units); err != nil {
		return SiteRecoveryReceipt{}, err
	}
	return input.capture(ctx, repo, units, release, native)
}

func (p NativeLNMPRecoveryProfile) verifyLocations(site NativeLNMPProfile) error {
	repository, err := filepath.EvalSymlinks(p.Repository)
	adminPassword, passwordErr := filepath.EvalSymlinks(p.AdminPassword)
	if err != nil || passwordErr != nil || repository != p.Repository || adminPassword != p.AdminPassword {
		return errors.Join(errNativeLNMPRecovery, err, passwordErr)
	}
	for _, dir := range []string{site.Content, site.Config, site.MySQLData, p.Release.Bundle} {
		if !disjointSnapshotLocations(dir, p.Repository) || !disjointSnapshotLocations(dir, p.AdminPassword) {
			return errNativeLNMPRecovery
		}
	}
	if !validUnitPath(p.AdminPassword) || p.AdminPassword == site.Password || !disjointSnapshotLocations(p.Repository, p.AdminPassword) {
		return errNativeLNMPRecovery
	}
	return nil
}

func (r *snapshotRepository) nativeRecoveryReplay(ctx context.Context, id string, expected NativeLNMPRecoverySource) (_ SiteRecoveryReceipt, _ bool, retErr error) {
	root, err := r.recoveryPointRoot(false)
	if errors.Is(err, os.ErrNotExist) {
		return SiteRecoveryReceipt{}, false, nil
	}
	if err != nil {
		return SiteRecoveryReceipt{}, false, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	name := id + ".json"
	if _, err := root.Lstat(retiredRecoveryPointPrefix + name); !errors.Is(err, os.ErrNotExist) {
		return SiteRecoveryReceipt{}, false, errors.Join(errSnapshotExists, err)
	}
	if _, err := root.Lstat(name); errors.Is(err, os.ErrNotExist) {
		return SiteRecoveryReceipt{}, false, nil
	} else if err != nil {
		return SiteRecoveryReceipt{}, false, err
	}
	current, err := readRecoveryPoint(root, name, id)
	if err != nil {
		return SiteRecoveryReceipt{}, false, err
	}
	if current.Point.NativeLNMP == nil {
		return SiteRecoveryReceipt{}, false, errSnapshotExists
	}
	actual := *current.Point.NativeLNMP
	actual.Configuration = RecoveryArtifact{}
	if actual != expected {
		return SiteRecoveryReceipt{}, false, errSnapshotExists
	}
	verified, err := r.verifyRecoveryPoint(ctx, id, current.SHA256)
	return verified, true, err
}

func (r *snapshotRepository) captureRecoveryArtifact(ctx context.Context, meta SnapshotManifest, capture func(io.Writer) error) (RecoveryArtifact, error) {
	written, err := r.writeSnapshot(ctx, meta, capture)
	if err != nil {
		return RecoveryArtifact{}, err
	}
	body, err := json.Marshal(written)
	if err != nil {
		return RecoveryArtifact{}, err
	}
	return RecoveryArtifact{Manifest: written, ManifestSHA256: sum(body)}, nil
}
