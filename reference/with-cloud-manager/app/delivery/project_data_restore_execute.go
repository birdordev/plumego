package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// ProjectDataRestoreEvidence 记录已发布且读回校验过的隔离恢复制品。
type ProjectDataRestoreEvidence struct {
	OperationID   string    `json:"operation_id"`
	PlanSHA       string    `json:"plan_sha256"`
	Bundle        string    `json:"bundle"`
	TreeSHA       string    `json:"tree_sha256"`
	StartedAt     time.Time `json:"started_at"`
	ReadBackAt    time.Time `json:"read_back_at"`
	ObservedRPOMS int64     `json:"observed_rpo_ms"`
	ObservedRTOMS int64     `json:"observed_rto_ms"`
}

// ValidFor 校验回执与已审批快照、操作及测量基线一致。
func (e ProjectDataRestoreEvidence) ValidFor(plan ProjectDataRestorePlan, operation, planSHA string) bool {
	return plan.Valid() && plan.Bundle == ProjectDataRestoreBundle(operation) && e.OperationID == operation &&
		hexDigestPattern.MatchString(planSHA) && e.PlanSHA == planSHA && e.Bundle == plan.Bundle &&
		hexDigestPattern.MatchString(e.TreeSHA) && !e.StartedAt.Before(plan.ReferenceAt) && !e.ReadBackAt.Before(e.StartedAt) &&
		e.ObservedRPOMS == plan.ReferenceAt.Sub(plan.SnapshotAt).Milliseconds() &&
		e.ObservedRTOMS == max(1, e.ReadBackAt.Sub(e.StartedAt).Milliseconds())
}

const projectDataRestoreRecord = "receipt.json"
const projectDataRestoreIntent = ".restore-intent"

type projectDataRestoreJob struct {
	site      projectDataRestoreSite
	plan      ProjectDataRestorePlan
	operation string
	planSHA   string
}

// ExecuteProjectDataRestore 解包至私有隔离目录，原子发布数据和校验回执。
func ExecuteProjectDataRestore(ctx context.Context, registry, repository, destination, operation, planSHA string,
	plan ProjectDataRestorePlan, authorize func(context.Context) error,
) (_ *ProjectDataRestoreEvidence, _ bool, retErr error) {
	if !identifier(operation) || !hexDigestPattern.MatchString(planSHA) || !plan.Valid() ||
		plan.Bundle != ProjectDataRestoreBundle(operation) {
		return nil, false, restorePhase("plan", ErrProjectReleaseIneligible)
	}
	job := projectDataRestoreJob{site: projectDataRestoreSite{registry, repository, destination}, plan: plan, operation: operation, planSHA: planSHA}
	r, units, err := job.site.roots()
	if err != nil {
		return nil, false, restorePhase("registry", err)
	}
	defer func() { retErr = errors.Join(retErr, units.Close(), r.Close()) }()
	archived := filepath.Join(registry, projectHistoryPath(registry, plan.Project))
	if err := verifyNativeReclaimOwnedPath(archived); err != nil {
		return nil, false, restorePhase("archive", err)
	}
	journal, lock, err := lockDeliveryDirectory(ctx, archived, ErrProjectReleaseIneligible)
	if err != nil {
		return nil, false, restorePhase("archive", err)
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), journal.Close()) }()
	verify := func() error {
		n, policy, target, err := job.site.scope(ctx, r, units, plan.Project)
		if err != nil || policy != plan.Policy || target != plan.DestinationSHA || n.HostSHA256 != plan.HostSHA {
			return errors.Join(ErrProjectReleaseIneligible, err)
		}
		return nil
	}
	if err := verify(); err != nil {
		return nil, false, restorePhase("baseline", err)
	}
	parent, err := os.OpenRoot(destination)
	if err != nil {
		return nil, false, restorePhase("destination", err)
	}
	defer func() { retErr = errors.Join(retErr, parent.Close()) }()
	info, err := parent.Stat(".")
	if err != nil {
		return nil, false, restorePhase("destination", err)
	}
	id, _ := workspaceRangeStat(info)
	if id == "" || sum([]byte(destination+"\x00"+sum([]byte(id)))) != plan.DestinationSHA {
		return nil, false, restorePhase("destination", ErrProjectReleaseIneligible)
	}
	if _, err := parent.Lstat(plan.Bundle); err == nil {
		proof, err := job.readback(ctx, parent)
		return proof, false, restorePhase("readback", err)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, false, restorePhase("readback", err)
	}
	if authorize == nil {
		if err := job.cleanup(ctx, parent); err != nil {
			return nil, false, restorePhase("stage_cleanup", err)
		}
		return nil, false, nil
	}
	repo, err := openRecoveryRepository(ctx, repository)
	if err != nil {
		return nil, false, restorePhase("repository", err)
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	started := time.Now().UTC()
	meta, err := repo.verifyProjectDataRestoreSnapshot(ctx, plan)
	if err != nil || started.Before(plan.ReferenceAt) {
		return nil, false, restorePhase("snapshot", errors.Join(ErrProjectReleaseIneligible, err))
	}
	if err := authorize(ctx); err != nil {
		return nil, false, restorePhase("authorization", err)
	}
	proof, err := job.restore(ctx, parent, meta, started, func() error {
		if err := verify(); err != nil {
			return err
		}
		return authorize(ctx)
	})
	return proof, true, err
}

func (j projectDataRestoreJob) restore(ctx context.Context, parent *os.Root, meta SnapshotManifest, started time.Time, beforePublish func() error) (_ *ProjectDataRestoreEvidence, retErr error) {
	stageName := j.stageName()
	if err := parent.Mkdir(stageName, 0700); err != nil {
		return nil, restorePhase("stage", err)
	}
	defer func() { retErr = errors.Join(retErr, parent.RemoveAll(stageName)) }()
	stage := filepath.Join(parent.Name(), stageName)
	root, err := parent.OpenRoot(stageName)
	if err != nil {
		return nil, restorePhase("stage", err)
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	if err := publishSiteContent(root, projectDataRestoreIntent, []byte(j.planSHA)); err != nil {
		return nil, restorePhase("stage", err)
	}
	if err := syncWorkspaceFolder(parent); err != nil {
		return nil, restorePhase("stage", err)
	}
	if err := restoreFileSnapshot(ctx, j.site.repository, meta.ID, filepath.Join(stage, "data"), validProjectDataPath,
		func(actual SnapshotManifest) bool { return actual == meta }, func() error { return ctx.Err() }); err != nil {
		return nil, restorePhase("restore", err)
	}
	tree, err := projectRestoreTree(ctx, root, true)
	if err != nil {
		return nil, restorePhase("readback", err)
	}
	at := time.Now().UTC()
	proof := ProjectDataRestoreEvidence{OperationID: j.operation, PlanSHA: j.planSHA, Bundle: j.plan.Bundle, TreeSHA: tree,
		StartedAt: started, ReadBackAt: at, ObservedRPOMS: j.plan.ReferenceAt.Sub(j.plan.SnapshotAt).Milliseconds(),
		ObservedRTOMS: max(1, at.Sub(started).Milliseconds())}
	raw, err := json.Marshal(proof)
	if err != nil {
		return nil, restorePhase("evidence", err)
	}
	if err := publishSiteContent(root, projectDataRestoreRecord, raw); err != nil {
		return nil, restorePhase("evidence", err)
	}
	if err := beforePublish(); err != nil {
		return nil, restorePhase("publish_authorization", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, restorePhase("publish", err)
	}
	if _, err := parent.Lstat(j.plan.Bundle); !errors.Is(err, os.ErrNotExist) {
		return nil, restorePhase("publish", errors.Join(ErrProjectReleaseIneligible, err))
	}
	if err := parent.Rename(stageName, j.plan.Bundle); err != nil {
		return nil, restorePhase("publish", err)
	}
	if err := syncWorkspaceFolder(parent); err != nil {
		return nil, restorePhase("publish", err)
	}
	return &proof, nil
}

func (j projectDataRestoreJob) stageName() string { return "." + j.plan.Bundle }

func (j projectDataRestoreJob) cleanup(ctx context.Context, parent *os.Root) (retErr error) {
	name := j.stageName()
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
	root, err := parent.OpenRoot(name)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	armed, err := protectedMarker(root, projectDataRestoreIntent, j.planSHA)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !armed {
		// 未写入阶段标记时，只允许移除尚未写入内容的空目录。
		if err := parent.Remove(name); err != nil {
			return err
		}
	} else if err := parent.RemoveAll(name); err != nil {
		return err
	}
	return syncWorkspaceFolder(parent)
}

func (j projectDataRestoreJob) readback(ctx context.Context, parent *os.Root) (_ *ProjectDataRestoreEvidence, retErr error) {
	info, err := parent.Lstat(j.plan.Bundle)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 || !lnmpRootOwned(info) {
		return nil, errors.Join(ErrProjectReleaseIneligible, err)
	}
	root, err := parent.OpenRoot(j.plan.Bundle)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	raw, err := readSiteDestination(root, projectDataRestoreRecord)
	if err != nil {
		return nil, err
	}
	var proof ProjectDataRestoreEvidence
	if err := decodeSiteJSON(raw, &proof); err != nil || !proof.ValidFor(j.plan, j.operation, j.planSHA) {
		return nil, errors.Join(ErrProjectReleaseIneligible, err)
	}
	tree, err := projectRestoreTree(ctx, root, false)
	if err != nil || tree != proof.TreeSHA {
		return nil, errors.Join(ErrProjectReleaseIneligible, err)
	}
	return &proof, nil
}

func projectRestoreTree(ctx context.Context, bundle *os.Root, durable bool) (_ string, retErr error) {
	path := filepath.Join(bundle.Name(), "data")
	if err := checkNativeReclaimMounts(path); err != nil {
		return "", err
	}
	info, err := bundle.Lstat("data")
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 || !lnmpRootOwned(info) {
		return "", errors.Join(ErrProjectReleaseIneligible, err)
	}
	root, err := bundle.OpenRoot("data")
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	digest := sha256.New()
	if err := backupSnapshotTree(ctx, root, &snapshotWriter{ctx: ctx, dst: digest}, validProjectDataPath, ""); err != nil {
		return "", err
	}
	if durable {
		err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.IsDir() {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			dir, err := root.OpenRoot(name)
			if err != nil {
				return err
			}
			return errors.Join(syncWorkspaceFolder(dir), dir.Close())
		})
	}
	return hex.EncodeToString(digest.Sum(nil)), err
}
