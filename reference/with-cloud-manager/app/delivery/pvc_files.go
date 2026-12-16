package delivery

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

const pvcFilesEngine = "pvc-files"
const pvcTransferContainer = "site-delivery"

var errPVCFiles = errors.New("cannot verify the Kubernetes PVC file transfer")

type PVCFileClaim struct {
	ClusterUID string `json:"cluster_uid"`
	Namespace  string `json:"namespace"`
	Claim      string `json:"claim"`
	UID        string `json:"uid"`
}

type PVCFileProfile struct {
	Name            string             `json:"name"`
	Kubernetes      kubernetes.Config  `json:"kubernetes"`
	Source          PVCFileClaim       `json:"source"`
	Target          *PVCFileClaim      `json:"target,omitempty"`
	Mount           string             `json:"mount"`
	Repository      string             `json:"repository"`
	BackupID        string             `json:"backup_id"`
	ManifestSHA     string             `json:"manifest_sha256,omitempty"`
	NewDirectory    string             `json:"new_directory,omitempty"`
	Recovery        *PVCRecoveryPolicy `json:"recovery,omitempty"`
	ConsoleRecovery bool               `json:"console_recovery,omitempty"`
}

type PVCFileReceipt struct {
	Manifest     SnapshotManifest `json:"manifest"`
	Source       PVCFileClaim     `json:"source"`
	Target       *PVCFileClaim    `json:"target,omitempty"`
	NewDirectory string           `json:"new_directory,omitempty"`
}

func (c PVCFileClaim) valid() bool {
	return provider.ValidWorkloadUID(c.ClusterUID) && provider.ValidWorkloadNamespace(c.Namespace) &&
		provider.ValidWorkloadName(c.Claim) && provider.ValidWorkloadUID(c.UID)
}

func (c PVCFileClaim) binding() string { return c.Namespace + "/" + c.Claim + "/" + c.UID }

func validPVCFilePath(name string) bool {
	if !fs.ValidPath(name) || name == "." || len(name) > 512 {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if len(part) > 128 || strings.ContainsAny(part, "\x00\\\r\n") {
			return false
		}
	}
	return true
}

func RunPVCFileTransfer(ctx context.Context, profile string, restore bool) (PVCFileReceipt, error) {
	var p PVCFileProfile
	if err := readPVCFileProfile(profile, &p); err != nil {
		return PVCFileReceipt{}, err
	}
	if p.Recovery != nil {
		return PVCFileReceipt{}, errPVCFiles
	}
	return p.runTransfer(ctx, restore)
}

func (p PVCFileProfile) runTransfer(ctx context.Context, restore bool) (PVCFileReceipt, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	mount, verify, closeClient, err := p.openMount(ctx, restore)
	if err != nil {
		return PVCFileReceipt{}, err
	}
	defer closeClient()
	receipt := PVCFileReceipt{Source: p.Source}
	if restore {
		receipt.Target, receipt.NewDirectory = p.Target, p.NewDirectory
		receipt.Manifest, err = p.restore(ctx, mount, verify)
	} else {
		receipt.Manifest, err = p.backup(ctx, mount, verify)
	}
	return receipt, err
}

func (p PVCFileProfile) openMount(ctx context.Context, restore bool) (workspaceBoundary, func() error, func(), error) {
	if privateDirectory(p.Repository) != nil || !disjointSnapshotLocations(p.Repository, p.Mount) {
		return "", nil, nil, errPVCFiles
	}
	if name, err := filepath.EvalSymlinks(p.Repository); err != nil || name != p.Repository {
		return "", nil, nil, errPVCFiles
	}
	return p.openPVCVolume(ctx, restore)
}

func (p PVCFileProfile) openPVCVolume(ctx context.Context, restore bool) (workspaceBoundary, func() error, func(), error) {
	claim, ok := p.transferClaim(restore)
	if !ok || runtime.GOOS != "linux" || !namePattern.MatchString(p.Name) || !namePattern.MatchString(p.BackupID) ||
		!validUnitPath(p.Mount) || p.Mount == "/" || p.Kubernetes.IdentityUID != claim.ClusterUID {
		return "", nil, nil, errPVCFiles
	}
	if name, err := filepath.EvalSymlinks(p.Mount); err != nil || name != p.Mount {
		return "", nil, nil, errPVCFiles
	}
	client, err := kubernetes.NewClient(p.Kubernetes)
	if err != nil {
		return "", nil, nil, err
	}
	binding := kubernetes.FilesystemClaimMount{Namespace: claim.Namespace, Claim: claim.Claim, ClaimUID: claim.UID,
		Pod: os.Getenv("POD_NAME"), PodUID: os.Getenv("POD_UID"), Container: pvcTransferContainer, Path: p.Mount,
		ReadOnly: !restore}
	verify := func() error { return client.VerifyFilesystemClaimMount(ctx, binding) }
	if err := verify(); err != nil {
		client.CloseIdleConnections()
		return "", nil, nil, err
	}
	mount, err := verifyPVCMount(p.Mount)
	if err != nil {
		client.CloseIdleConnections()
		return "", nil, nil, err
	}
	return mount, verify, client.CloseIdleConnections, nil
}

func readPVCFileProfile(path string, p *PVCFileProfile) (retErr error) {
	if !safeAbsolute(path) {
		return errPVCFiles
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	name := filepath.Base(path)
	before, err := root.Stat(name)
	if err != nil || !before.Mode().IsRegular() || before.Mode().Perm()&0077 != 0 || before.Size() > 64<<10 {
		return errPVCFiles
	}
	file, err := root.Open(name)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	after, err := file.Stat()
	if err != nil || !os.SameFile(before, after) || after.Mode().Perm()&0077 != 0 {
		return errPVCFiles
	}
	raw, err := io.ReadAll(io.LimitReader(file, (64<<10)+1))
	if err != nil || len(raw) > 64<<10 || decodeSiteJSON(raw, p) != nil {
		return errPVCFiles
	}
	return nil
}

func (p PVCFileProfile) transferClaim(restore bool) (PVCFileClaim, bool) {
	if !p.Source.valid() {
		return PVCFileClaim{}, false
	}
	if !restore {
		return p.Source, p.Target == nil && p.NewDirectory == "" && p.ManifestSHA == ""
	}
	if p.Target == nil || !p.Target.valid() || p.Target.UID == p.Source.UID ||
		(p.Target.ClusterUID == p.Source.ClusterUID && p.Target.Namespace == p.Source.Namespace && p.Target.Claim == p.Source.Claim) ||
		!namePattern.MatchString(p.NewDirectory) || !hexDigestPattern.MatchString(p.ManifestSHA) {
		return PVCFileClaim{}, false
	}
	return *p.Target, true
}

func verifyPVCMount(path string) (_ workspaceBoundary, retErr error) {
	dir, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, dir.Close()) }()
	parent, err := os.Open(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, parent.Close()) }()
	mount, err := detectWorkspaceMount(dir)
	inherited, parentErr := detectWorkspaceMount(parent)
	if err != nil || parentErr != nil || mount == "" || inherited == mount {
		return "", errPVCFiles
	}
	return mount, nil
}

func (p PVCFileProfile) backup(ctx context.Context, mount workspaceBoundary, verify func() error) (_ SnapshotManifest, retErr error) {
	root, err := os.OpenRoot(p.Mount)
	if err != nil {
		return SnapshotManifest{}, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	if err := mount.checkDirectory(root); err != nil {
		return SnapshotManifest{}, err
	}
	meta := SnapshotManifest{ID: p.BackupID, Engine: pvcFilesEngine, Source: p.Name,
		EngineID: p.Source.ClusterUID, Database: p.Source.binding()}
	return writeSnapshot(ctx, p.Repository, meta, func(dst io.Writer) error {
		if err := backupSnapshotTree(ctx, root, dst, validPVCFilePath, mount); err != nil {
			return err
		}
		return verify()
	})
}

func (p PVCFileProfile) pinnedSnapshot() (SnapshotManifest, error) {
	var pinned SnapshotManifest
	raw, err := readPrivate(filepath.Join(p.Repository, p.BackupID, "manifest.json"), 64<<10)
	if err != nil || sum(raw) != p.ManifestSHA || decodeSiteJSON(raw, &pinned) != nil || p.checkSnapshotSource(pinned) != nil ||
		pinned.Version != 1 || !hexDigestPattern.MatchString(pinned.SHA256) ||
		pinned.Bytes <= 0 || pinned.Bytes > maxSnapshotBytes || pinned.CreatedAt.IsZero() || privateDirectory(p.Mount) != nil {
		return pinned, errPVCFiles
	}
	return pinned, nil
}

func (p PVCFileProfile) checkSnapshotSource(meta SnapshotManifest) error {
	if meta.Engine != pvcFilesEngine || meta.Source != p.Name || meta.EngineID != p.Source.ClusterUID ||
		meta.Database != p.Source.binding() || meta.ID != p.BackupID {
		return errPVCFiles
	}
	return nil
}

func (p PVCFileProfile) restore(ctx context.Context, mount workspaceBoundary, verify func() error) (SnapshotManifest, error) {
	pinned, err := p.pinnedSnapshot()
	if err != nil {
		return pinned, err
	}
	gate := func() error {
		current, err := verifyPVCMount(p.Mount)
		if err != nil || current != mount {
			return errPVCFiles
		}
		return verify()
	}
	err = restoreFileSnapshot(ctx, p.Repository, p.BackupID, filepath.Join(p.Mount, p.NewDirectory), validPVCFilePath,
		func(meta SnapshotManifest) bool { return meta == pinned }, gate)
	return pinned, err
}
