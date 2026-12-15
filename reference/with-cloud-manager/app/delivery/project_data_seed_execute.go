package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

const projectDataSeedMarker = ".seed-intent"

type projectDataSeedRecord struct {
	Operation string `json:"operation"`
	Approval  string `json:"approval_sha256"`
	Directory string `json:"directory_sha256"`
}

type projectDataSeedJob struct {
	site                ProjectDataSeedSite
	plan                ProjectDataSeedPlan
	operation, approval string
}

func (j projectDataSeedJob) key() string {
	return "seed-" + sum([]byte(j.operation))
}

// Execute 为新项目创建数据目录，并以目录身份对账已发布的导入。
func (s ProjectDataSeedSite) Execute(ctx context.Context, operation, approval string, plan ProjectDataSeedPlan, gate func(context.Context) error) (_ bool, _ bool, retErr error) {
	if !identifier(operation) || !hexDigestPattern.MatchString(approval) || !plan.Valid() {
		return false, false, restorePhase("plan", ErrProjectReleaseIneligible)
	}
	j := projectDataSeedJob{site: s, plan: plan, operation: operation, approval: approval}
	source, dest, err := s.describe(ctx, plan.Original)
	if err != nil || source.HostSHA256 != plan.HostSHA || dest.fingerprint != plan.PolicySHA {
		return false, false, restorePhase("baseline", errors.Join(ErrProjectReleaseIneligible, err))
	}
	registry, lock, err := lockDeliveryDirectory(ctx, s.Registry, ErrProjectReleaseIneligible)
	if err != nil {
		return false, false, restorePhase("registry", err)
	}
	defer func() { retErr = errors.Join(retErr, registry.Close(), lock.Close()) }()
	journalPath := filepath.Join(s.Registry, projectHistoryPath(s.Registry, plan.Original))
	if err := verifyNativeReclaimOwnedPath(journalPath); err != nil {
		return false, false, restorePhase("archive", err)
	}
	journal, journalLock, err := lockDeliveryDirectory(ctx, journalPath, ErrProjectReleaseIneligible)
	if err != nil {
		return false, false, restorePhase("archive", err)
	}
	defer func() { retErr = errors.Join(retErr, journal.Close(), journalLock.Close()) }()
	parent, err := dest.open()
	if err != nil {
		return false, false, restorePhase("destination", err)
	}
	defer func() { retErr = errors.Join(retErr, parent.Close()) }()
	// 多个连接器可能共用模板数据根，按文件系统目录加锁以避免重复发布。
	destinationLock, err := parent.Open(".")
	if err != nil {
		return false, false, restorePhase("destination_lock", err)
	}
	defer func() { retErr = errors.Join(retErr, destinationLock.Close()) }()
	if err := waitForDeliveryLock(ctx, destinationLock); err != nil {
		return false, false, restorePhase("destination_lock", err)
	}
	if _, err := parent.Lstat(plan.Project); err == nil {
		complete, err := j.observe(parent, journal)
		if gate == nil && (complete || errors.Is(err, os.ErrNotExist)) {
			return complete, false, restorePhase("stage_cleanup", j.cleanup(ctx, parent))
		}
		return complete, false, err
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, false, restorePhase("destination", err)
	}
	if gate == nil {
		return false, false, restorePhase("stage_cleanup", j.cleanup(ctx, parent))
	}
	if err := s.checkNewProject(ctx, registry, parent, dest, plan.Project); err != nil {
		return false, false, restorePhase("destination", err)
	}
	bundle, err := s.openSeedSource(ctx, plan.Source, false)
	if err != nil {
		return false, false, restorePhase("source", err)
	}
	defer func() { retErr = errors.Join(retErr, bundle.Close()) }()
	if err := gate(ctx); err != nil {
		return false, false, restorePhase("authorization", err)
	}
	err = j.publish(ctx, parent, journal, bundle, dest, func() error {
		source, current, err := s.describe(ctx, plan.Original)
		if err != nil || source.HostSHA256 != plan.HostSHA || current != dest {
			return errors.Join(ErrProjectReleaseIneligible, err)
		}
		if err := s.checkNewProject(ctx, registry, parent, dest, plan.Project); err != nil {
			return err
		}
		return gate(ctx)
	})
	return err == nil, true, err
}

func (j projectDataSeedJob) observe(parent, journal *os.Root) (bool, error) {
	raw, err := readSiteDestination(journal, j.key()+".json")
	if err != nil {
		return false, restorePhase("readback", err)
	}
	var record projectDataSeedRecord
	if err := decodeSiteJSON(raw, &record); err != nil || record.Operation != j.operation || record.Approval != j.approval ||
		!hexDigestPattern.MatchString(record.Directory) || projectDataIdentity(filepath.Join(parent.Name(), j.plan.Project)) != record.Directory {
		return false, restorePhase("readback", errors.Join(ErrProjectReleaseIneligible, err))
	}
	return true, nil
}

func (j projectDataSeedJob) publish(ctx context.Context, parent, journal, bundle *os.Root, dest projectDataSeedDestination, authorize func() error) (retErr error) {
	stageName := "." + j.key()
	if err := parent.Mkdir(stageName, 0700); err != nil {
		return restorePhase("stage", err)
	}
	defer func() { retErr = errors.Join(retErr, parent.RemoveAll(stageName)) }()
	stage, err := parent.OpenRoot(stageName)
	if err != nil {
		return restorePhase("stage", err)
	}
	defer func() { retErr = errors.Join(retErr, stage.Close()) }()
	if err := publishProtectedMarker(stage, projectDataSeedMarker, j.approval); err != nil {
		return restorePhase("stage", err)
	}
	if err := syncWorkspaceFolder(parent); err != nil {
		return restorePhase("stage", err)
	}
	if err := stage.Mkdir("data", 0700); err != nil {
		return restorePhase("stage", err)
	}
	data, err := stage.OpenRoot("data")
	if err != nil {
		return restorePhase("stage", err)
	}
	defer func() { retErr = errors.Join(retErr, data.Close()) }()
	if err := copyProjectSeed(ctx, bundle, data, j.plan.Source.TreeSHA); err != nil {
		return restorePhase("copy", err)
	}
	if err := fs.WalkDir(data.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := data.Chown(name, dest.uid, dest.gid); err != nil {
			return err
		}
		file, err := data.Open(name)
		if err != nil {
			return err
		}
		return errors.Join(file.Sync(), file.Close())
	}); err != nil {
		return restorePhase("ownership", err)
	}
	identity := projectDataIdentity(data.Name())
	if identity == "" {
		return restorePhase("readback", ErrProjectReleaseIneligible)
	}
	record, err := json.Marshal(projectDataSeedRecord{Operation: j.operation, Approval: j.approval, Directory: identity})
	if err != nil {
		return restorePhase("evidence", err)
	}
	if err := authorize(); err != nil {
		return restorePhase("publish_authorization", err)
	}
	if err := ctx.Err(); err != nil {
		return restorePhase("publish", err)
	}
	if _, err := parent.Lstat(j.plan.Project); !errors.Is(err, os.ErrNotExist) {
		return restorePhase("publish", errors.Join(ErrProjectReleaseIneligible, err))
	}
	if err := publishSiteContent(journal, j.key()+".json", record); err != nil {
		return restorePhase("evidence", err)
	}
	if err := syncWorkspaceFolder(stage); err != nil {
		return restorePhase("stage", err)
	}
	if _, err := parent.Lstat(j.plan.Project); !errors.Is(err, os.ErrNotExist) {
		return restorePhase("publish", errors.Join(ErrProjectReleaseIneligible, err))
	}
	if err := parent.Rename(filepath.Join(stageName, "data"), j.plan.Project); err != nil {
		return restorePhase("publish", err)
	}
	return restorePhase("publish", syncWorkspaceFolder(parent))
}

func (j projectDataSeedJob) cleanup(ctx context.Context, parent *os.Root) (retErr error) {
	name := "." + j.key()
	info, err := parent.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 || !lnmpRootOwned(info) {
		return errors.Join(ErrProjectReleaseIneligible, err)
	}
	if err := checkNativeReclaimMounts(filepath.Join(parent.Name(), name)); err != nil {
		return err
	}
	stage, err := parent.OpenRoot(name)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, stage.Close()) }()
	armed, err := protectedMarker(stage, projectDataSeedMarker, j.approval)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if armed {
		err = parent.RemoveAll(name)
	} else {
		err = parent.Remove(name)
	}
	if err != nil {
		return err
	}
	return syncWorkspaceFolder(parent)
}

func copyProjectSeed(ctx context.Context, bundle, target *os.Root, expected string) (retErr error) {
	if err := checkNativeReclaimMounts(filepath.Join(bundle.Name(), "data")); err != nil {
		return err
	}
	info, err := bundle.Lstat("data")
	if err != nil || !info.IsDir() || !lnmpRootOwned(info) || info.Mode().Perm() != 0700 {
		return errors.Join(ErrProjectReleaseIneligible, err)
	}
	source, err := bundle.OpenRoot("data")
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, source.Close()) }()
	read, write := io.Pipe()
	digest := sha256.New()
	produced := make(chan error, 1)
	go func() {
		err := backupSnapshotTree(ctx, source, &snapshotWriter{ctx: ctx, dst: io.MultiWriter(digest, write)}, validProjectDataPath, "")
		produced <- errors.Join(err, write.CloseWithError(err))
	}()
	err = extractSnapshotTree(ctx, target, read, validProjectDataPath)
	if err == nil {
		_, err = io.Copy(io.Discard, read)
	}
	if err := errors.Join(err, read.CloseWithError(err), <-produced); err != nil {
		return err
	}
	if hex.EncodeToString(digest.Sum(nil)) != expected {
		return ErrProjectReleaseIneligible
	}
	return nil
}
