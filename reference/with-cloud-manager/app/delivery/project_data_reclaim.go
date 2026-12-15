package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const ProjectDataReclaim = "reclaim-data"

const projectDataReclaimApproval = ".project-data-reclaim-approval"
const projectDataReclaimPurging = ".project-data-reclaim-purging"
const projectDataReclaimComplete = ".project-data-reclaim-complete"

// ProjectDataReclaimPlan 绑定退役项目的数据目录和恢复副本。
type ProjectDataReclaimPlan struct {
	Project      string                    `json:"project"`
	HostSHA      string                    `json:"host_sha256"`
	DirectorySHA string                    `json:"directory_sha256"`
	TreeSHA      string                    `json:"tree_sha256"`
	Snapshot     ProjectDataBackupEvidence `json:"snapshot"`
	Policy       ProjectDataBackupPolicy   `json:"policy"`
	ProtectUntil time.Time                 `json:"protect_until"`
	SHA256       string                    `json:"sha256"`
}

type projectDataReclaimSession struct {
	repo               *snapshotRepository
	journal, parent    *os.Root
	plan               ProjectDataReclaimPlan
	active, quarantine string
	verifyRetired      func(context.Context) error
	markerSHA          string
}

// Valid 校验字段和站点计划摘要。
func (p ProjectDataReclaimPlan) Valid() bool {
	return ValidNativeProjectName(p.Project) && hexDigestPattern.MatchString(p.HostSHA) &&
		hexDigestPattern.MatchString(p.DirectorySHA) && hexDigestPattern.MatchString(p.TreeSHA) &&
		p.Snapshot.Valid() && p.Policy.Valid() && validRecoveryProtectionDeadline(p.ProtectUntil) &&
		p.SHA256 != "" && p.SHA256 == p.fingerprint()
}

func (p ProjectDataReclaimPlan) fingerprint() string {
	p.SHA256 = ""
	raw, err := json.Marshal(p)
	if err != nil {
		return ""
	}
	return sum(raw)
}

type projectDataReclaimRequest struct {
	approval  string
	operation string
	resume    bool
	authorize func(context.Context) error
}

// PlanProjectDataReclaim 校验退役目标和完整的恢复制品。
func PlanProjectDataReclaim(ctx context.Context, registry, repository, project, snapshot, manifest string) (ProjectDataReclaimPlan, error) {
	return projectDataReclaim(ctx, registry, repository, project, snapshot, manifest, projectDataReclaimRequest{})
}

// ApplyProjectDataReclaim 使用经复核的计划摘要执行回收，重试时继续原操作。
func ApplyProjectDataReclaim(ctx context.Context, registry, repository, project, snapshot, manifest, approval string) (ProjectDataReclaimPlan, error) {
	if !hexDigestPattern.MatchString(approval) {
		return ProjectDataReclaimPlan{}, restorePhase("approval", ErrProjectReleaseIneligible)
	}
	return projectDataReclaim(ctx, registry, repository, project, snapshot, manifest, projectDataReclaimRequest{
		approval: approval, authorize: func(ctx context.Context) error { return ctx.Err() },
	})
}

// ExecuteProjectDataReclaim 仅在取得写入授权后隔离数据。对账可继续已经隔离的回收。
func ExecuteProjectDataReclaim(ctx context.Context, registry, repository, operation string, plan ProjectDataReclaimPlan,
	resume bool, authorize func(context.Context) error,
) (completed, dispatched bool, err error) {
	if !identifier(operation) || !plan.Valid() {
		return false, false, restorePhase("plan", ErrProjectReleaseIneligible)
	}
	request := projectDataReclaimRequest{approval: plan.SHA256, operation: operation, resume: resume}
	if authorize != nil {
		request.authorize = func(ctx context.Context) error {
			if err := authorize(ctx); err != nil {
				return err
			}
			dispatched = true
			return nil
		}
	}
	_, err = projectDataReclaim(ctx, registry, repository, plan.Project, plan.Snapshot.ID, plan.Snapshot.ManifestSHA256, request)
	if errors.Is(err, errProjectDataReclaimPending) && authorize == nil {
		return false, false, nil
	}
	return err == nil, dispatched, err
}

// ErrProjectDataReclaimNotStarted 表示站点确认原目录未隔离，可以重新预检和审批。
var ErrProjectDataReclaimNotStarted = errors.New("project data reclamation did not detach the source")

var errProjectDataReclaimPending = errors.New("project data reclamation has not completed")

func projectDataReclaim(ctx context.Context, registryPath, repository, project, snapshot, manifest string, request projectDataReclaimRequest) (_ ProjectDataReclaimPlan, retErr error) {
	var plan ProjectDataReclaimPlan
	if !ValidNativeProjectName(project) || !strings.HasPrefix(snapshot, "project-data-") ||
		!namePattern.MatchString(snapshot) || !hexDigestPattern.MatchString(manifest) {
		return plan, restorePhase("plan", ErrProjectReleaseIneligible)
	}
	if err := verifyNativeReclaimOwnedPath(registryPath); err != nil {
		return plan, restorePhase("registry", err)
	}
	if err := verifyNativeReclaimOwnedPath(repository); err != nil {
		return plan, restorePhase("repository", err)
	}
	registry, err := os.OpenRoot(registryPath)
	if err != nil {
		return plan, restorePhase("registry", err)
	}
	defer func() { retErr = errors.Join(retErr, registry.Close()) }()
	journalPath := filepath.Join(registryPath, projectHistoryPath(registryPath, project))
	if err := verifyNativeReclaimOwnedPath(journalPath); err != nil {
		return plan, restorePhase("journal", err)
	}
	journal, lock, err := lockDeliveryDirectory(ctx, journalPath, errProjectRelease)
	if err != nil {
		return plan, restorePhase("journal", err)
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), journal.Close()) }()
	units, err := os.OpenRoot(systemUnitDirectory)
	if err != nil {
		return plan, restorePhase("unit_directory", err)
	}
	defer func() { retErr = errors.Join(retErr, units.Close()) }()
	native, policy, err := projectDataProtectionScope(ctx, registry, units, project, repository)
	if err != nil {
		return plan, restorePhase("baseline", err)
	}
	reservation, err := readSiteDestination(registry, retainedProjectDataPath(native.DataIdentity))
	if err != nil || string(reservation) != project {
		return plan, restorePhase("reservation", errors.Join(ErrProjectReleaseIneligible, err))
	}
	archive, err := readProjectRegistryArchive(registry, project)
	if err != nil {
		return plan, restorePhase("archive", err)
	}
	repo, err := openRecoveryRepository(ctx, repository)
	if err != nil {
		return plan, restorePhase("repository", err)
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	info, err := repo.root.Stat(".")
	if err != nil {
		return plan, restorePhase("repository", err)
	}
	id, _ := workspaceRangeStat(info)
	if id == "" || sum([]byte(repository+"\x00"+sum([]byte(id)))) != policy.RepositorySHA {
		return plan, restorePhase("repository", ErrProjectReleaseIneligible)
	}
	artifact, err := repo.verifiedRecoveryArtifact(ctx, snapshot)
	if err != nil || artifact.ManifestSHA256 != manifest || artifact.Manifest.Engine != projectDataSnapshotEngine ||
		artifact.Manifest.Source != project || artifact.Manifest.EngineID != native.HostSHA256 ||
		!hexDigestPattern.MatchString(artifact.Manifest.ProjectDataTreeSHA256) {
		return plan, restorePhase("snapshot", errors.Join(ErrProjectReleaseIneligible, err))
	}
	plan = ProjectDataReclaimPlan{Project: project, HostSHA: native.HostSHA256, DirectorySHA: native.DataIdentity,
		TreeSHA: artifact.Manifest.ProjectDataTreeSHA256, Policy: policy, ProtectUntil: archive.Policy.ProtectUntil,
		Snapshot: ProjectDataBackupEvidence{ID: snapshot, ManifestSHA256: manifest, PayloadSHA256: artifact.Manifest.SHA256, Bytes: artifact.Manifest.Bytes}}
	plan.SHA256 = plan.fingerprint()
	if !plan.Valid() || request.approval != "" && request.approval != plan.SHA256 {
		return plan, restorePhase("approval", ErrProjectReleaseIneligible)
	}
	parent, err := os.OpenRoot(filepath.Dir(native.Configuration.Data))
	if err != nil {
		return plan, restorePhase("directory", err)
	}
	defer func() { retErr = errors.Join(retErr, parent.Close()) }()
	session := projectDataReclaimSession{repo: repo, journal: journal, parent: parent, plan: plan,
		active: filepath.Base(native.Configuration.Data), quarantine: ".plumego-project-data-" + native.DataIdentity}
	session.verifyRetired = func(ctx context.Context) error { return native.verifyRetiredUnit(ctx, units) }
	session.markerSHA = plan.SHA256
	if request.operation != "" {
		session.markerSHA = sum([]byte("project-data-reclaim-operation-v1\x00" + request.operation + "\x00" + plan.SHA256))
	}
	if request.approval == "" {
		return plan, restorePhase("baseline", session.verifyTree(ctx, session.active))
	}
	if time.Now().Before(plan.ProtectUntil) {
		return plan, restorePhase("retention", ErrProjectReleaseIneligible)
	}
	return plan, restorePhase("reclaim", session.apply(ctx, request))
}
