package delivery

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const nativeReclaimPrefix = ".native-lnmp-reclaim-"
const nativeReclaimScheduled = "scheduled"
const nativeReclaimPurging = "reclaiming"
const nativeReclaimComplete = "reclaimed"
const nativeReclaimCancelled = "cancelled"

type nativeReclaimJob struct {
	Site          string                 `json:"site"`
	Host          string                 `json:"host_sha256"`
	ReleaseSHA    string                 `json:"release_sha256"`
	ApprovalSHA   string                 `json:"approval_sha256"`
	RecoveryPoint string                 `json:"recovery_point"`
	RecoverySHA   string                 `json:"recovery_sha256"`
	TreeSHA       string                 `json:"tree_sha256"`
	DirectoryID   string                 `json:"directory_identity"`
	Tree          nativeReclaimDirectory `json:"directory"`
	Units         [3]string              `json:"unit_sha256"`
	ContentsSHA   string                 `json:"contents_sha256"`
	Gateway       string                 `json:"gateway"`
	AdminSocket   string                 `json:"admin_socket"`
	Domains       []string               `json:"domains"`
	HTTPPort      int                    `json:"http_port"`
	ProtectUntil  time.Time              `json:"protect_until"`
	State         string                 `json:"state"`
}

func (j nativeReclaimJob) valid() bool {
	hashes := []string{j.Host, j.ReleaseSHA, j.ApprovalSHA, j.RecoverySHA, j.TreeSHA, j.ContentsSHA}
	hashes = append(hashes, j.Units[:]...)
	return namePattern.MatchString(j.Site) && len(j.Site) <= 40 && namePattern.MatchString(j.RecoveryPoint) &&
		namePattern.MatchString(j.Gateway) && safeAbsolute(j.AdminSocket) && validRetirementDomains(j.Domains) &&
		!slices.ContainsFunc(hashes, func(s string) bool { return !hexDigestPattern.MatchString(s) }) &&
		j.HTTPPort >= 1024 && j.HTTPPort <= 65535 && validRecoveryProtectionDeadline(j.ProtectUntil) && j.Tree.valid() &&
		identifier(j.DirectoryID) && (j.State == nativeReclaimScheduled || j.State == nativeReclaimPurging ||
		j.State == nativeReclaimComplete || j.State == nativeReclaimCancelled)
}

func (r *snapshotRepository) openNativeReclaims() (*os.Root, error) {
	if err := verifyNativeReclaimOwnedPath(filepath.Join(r.path, recoveryPointDirectory)); err != nil {
		return nil, err
	}
	return r.recoveryPointRoot(false)
}

func nativeReclaimName(id string) string {
	return nativeReclaimPrefix + id + ".json"
}

func readNativeReclaimJob(root *os.Root, point string) (nativeReclaimJob, error) {
	return readNativeReclaimRecord(root, nativeReclaimName(point), point)
}

func readNativeReclaimRecord(root *os.Root, name, point string) (nativeReclaimJob, error) {
	var job nativeReclaimJob
	info, err := root.Lstat(name)
	if err != nil {
		return job, err
	}
	if !lnmpRootOwned(info) {
		return job, errNativeReclaim
	}
	raw, err := readSiteDestination(root, name)
	if err != nil {
		return job, err
	}
	if err := decodeSiteJSON(raw, &job); err != nil || !job.valid() || job.RecoveryPoint != point {
		return job, errors.Join(errNativeReclaim, err)
	}
	canonical, err := json.Marshal(job)
	if err != nil || !bytes.Equal(raw, canonical) {
		return job, errors.Join(errNativeReclaim, err)
	}
	return job, nil
}

func nativeReclaimHistoryName(approval string) string {
	return ".retired-native-reclaim-" + approval + ".json"
}

func archiveNativeReclaimCancellation(root *os.Root, job nativeReclaimJob) error {
	name := nativeReclaimHistoryName(job.ApprovalSHA)
	err := root.Link(nativeReclaimName(job.RecoveryPoint), name)
	if errors.Is(err, os.ErrExist) {
		raw, readErr := readSiteDestination(root, name)
		expected, encodeErr := json.Marshal(job)
		if readErr != nil || encodeErr != nil || !bytes.Equal(raw, expected) {
			return errors.Join(errNativeReclaim, readErr, encodeErr)
		}
	} else if err != nil {
		return err
	}
	return syncWorkspaceFolder(root)
}

func (j nativeReclaimJob) write(root *os.Root, replace bool) error {
	if !j.valid() {
		return errNativeReclaim
	}
	raw, err := json.Marshal(j)
	if err != nil {
		return err
	}
	name := nativeReclaimName(j.RecoveryPoint)
	if !replace {
		return publishSiteContent(root, name, raw)
	}
	stage := ".native-reclaim-stage-" + rand.Text()
	if err := publishSiteContent(root, stage, raw); err != nil {
		return errors.Join(err, removeRecoveryHoldStage(root, stage))
	}
	if err := root.Rename(stage, name); err != nil {
		return errors.Join(err, removeRecoveryHoldStage(root, stage))
	}
	return syncWorkspaceFolder(root)
}

func (g *Gateway) approvedNativeReclaim(ctx context.Context, repo *snapshotRepository, units *os.Root, release nativeLNMPRelease,
	approved GatewayIntent, manifest GatewayRetirementManifest, execute bool, authorize func(context.Context) error,
) (_ bool, _ bool, retErr error) {
	root, err := repo.openNativeReclaims()
	if err != nil {
		return false, false, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	job, err := readNativeReclaimJob(root, manifest.RecoveryPoint)
	rearm := err == nil && job.State == nativeReclaimCancelled && job.ApprovalSHA != approved.SHA256
	if err == nil && !rearm {
		if job.State == nativeReclaimCancelled || job.ApprovalSHA != approved.SHA256 || job.TreeSHA != manifest.ReclaimTreeSHA {
			return false, false, errNativeReclaim
		}
		return true, false, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, false, err
	}
	if !execute {
		return false, false, nil
	}
	previous := job
	tree, err := g.nativeReclaimDirectory(release.site)
	if err != nil {
		return false, false, err
	}
	parent, err := tree.openParent()
	if err != nil {
		return false, false, err
	}
	defer func() { retErr = errors.Join(retErr, parent.Close()) }()
	id, treeSHA, err := tree.identity(parent, filepath.Base(tree.Path))
	if err != nil || treeSHA != manifest.ReclaimTreeSHA {
		return false, false, errors.Join(errNativeReclaim, err)
	}
	job = nativeReclaimJob{Site: release.site.Name, Host: g.retiringHost, ReleaseSHA: g.retiringNative.bundle.SHA256,
		ApprovalSHA: approved.SHA256, RecoveryPoint: manifest.RecoveryPoint, RecoverySHA: manifest.RecoverySHA,
		TreeSHA: treeSHA, Tree: tree, DirectoryID: id, Gateway: g.profile.Name, AdminSocket: g.profile.AdminSocket,
		Domains: manifest.Domains, HTTPPort: release.site.WebPort, ProtectUntil: manifest.ProtectUntil, State: nativeReclaimScheduled}
	for i, unit := range release.units {
		job.Units[i] = sum([]byte(release.files[unit]))
	}
	if err := job.checkUnitsStopped(ctx, units, false); err != nil {
		return false, false, err
	}
	job.ContentsSHA, err = nativeReclaimContents(ctx, parent, filepath.Base(tree.Path))
	if err != nil {
		return false, false, err
	}
	if err := errors.Join(authorize(ctx), ctx.Err()); err != nil {
		return false, false, err
	}
	if rearm {
		if err := archiveNativeReclaimCancellation(root, previous); err != nil {
			return false, true, err
		}
	}
	if err := job.write(root, rearm); err != nil {
		return false, true, err
	}
	return true, true, nil
}

func nativeReclaimPointID(file string) (string, bool) {
	suffix, ok := strings.CutPrefix(file, nativeReclaimPrefix)
	id, jsonFile := strings.CutSuffix(suffix, ".json")
	return id, ok && jsonFile && namePattern.MatchString(id)
}

func VerifyNativeLNMPReclamation(ctx context.Context, profile string, approved GatewayIntent) (_ bool, retErr error) {
	manifest, err := ParseGatewayRetirementManifest(approved.Manifest)
	if err != nil || manifest.ReclaimTreeSHA == "" {
		return false, err
	}
	if approved.Lifecycle != "retire" ||
		approved.SHA256 != GatewayRetirementFingerprint(approved.Name, approved.Version, approved.ArtifactSHA256, approved.BaselineSHA256, approved.Manifest) {
		return false, errNativeReclaim
	}
	var cfg GatewayProfile
	if err := DecodeFile(profile, &cfg); err != nil {
		return false, err
	}
	if cfg.Retirement == nil || cfg.Name != approved.Name || cfg.Version != approved.Version ||
		cfg.Retirement.ReclaimDirectory == "" || cfg.Retirement.NativeLNMP == nil {
		return false, errNativeReclaim
	}
	repo, err := openRecoveryRepository(ctx, cfg.Retirement.Repository)
	if err != nil {
		return false, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	root, err := repo.openNativeReclaims()
	if err != nil {
		return false, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	job, err := readNativeReclaimJob(root, manifest.RecoveryPoint)
	if err != nil {
		return false, err
	}
	host, err := ServiceHostIdentity()
	if err != nil || job.Host != host || job.Gateway != cfg.Name || job.AdminSocket != cfg.AdminSocket ||
		job.Tree.Path != cfg.Retirement.ReclaimDirectory || job.ReleaseSHA != cfg.Retirement.NativeLNMP.SHA256 ||
		job.ApprovalSHA != approved.SHA256 || job.TreeSHA != manifest.ReclaimTreeSHA ||
		job.RecoverySHA != manifest.RecoverySHA || job.Site != manifest.Application {
		return false, errors.Join(errNativeReclaim, err)
	}
	return job.State == nativeReclaimComplete, nil
}
