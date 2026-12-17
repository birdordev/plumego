package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// ProtectionAudit 只公开汇总，仓库路径、成员清单和可用于回收的预览摘要仅保留在站点。
type ProtectionAudit struct {
	Schedule  string                `json:"schedule"`
	State     string                `json:"state"`
	CheckedAt time.Time             `json:"checked_at"`
	Usage     *ProtectionAuditUsage `json:"usage,omitempty"`
}

type ProtectionAuditUsage struct {
	Snapshots    int   `json:"snapshots"`
	MaxSnapshots int   `json:"max_snapshots"`
	Published    int64 `json:"published_bytes,string"`
	Staged       int64 `json:"staged_bytes,string"`
	Retired      int64 `json:"retired_bytes,string"`
	MaxBytes     int64 `json:"max_bytes,string"`
	Retention    bool  `json:"retention"`
	Protected    int   `json:"protected"`
	Unresolved   int   `json:"unresolved_protected"`
	Unverified   int   `json:"unverified"`
	Candidates   int   `json:"candidates"`
	Pending      int   `json:"pending_reclaim"`
	Blocked      int   `json:"blocked_reclaim"`
}

func (a ProtectionAudit) ValidFor(schedule string) bool {
	if a.Schedule != schedule || a.CheckedAt.IsZero() || a.CheckedAt.After(time.Now().Add(30*time.Second)) {
		return false
	}
	u := a.Usage
	switch a.State {
	case "running", "failed":
		return u == nil
	case "complete":
		if u == nil || u.MaxBytes < 0 || u.MaxSnapshots < 0 || u.MaxSnapshots > 100000 ||
			u.Snapshots < 0 || u.Protected < 0 || u.Unresolved < 0 || u.Unverified < 0 ||
			u.Candidates < 0 || u.Pending < 0 || u.Blocked < 0 ||
			u.Protected > u.Snapshots || u.Candidates > u.Snapshots-u.Protected {
			return false
		}
		var total int64
		for _, size := range []int64{u.Published, u.Staged, u.Retired} {
			if size < 0 || addRepositoryUsage(&total, size) != nil {
				return false
			}
		}
		return u.Retention || u.Protected == 0 && u.Unresolved == 0 && u.Unverified == 0 && u.Candidates == 0 && u.Pending == 0 && u.Blocked == 0
	default:
		return false
	}
}

func protectionAuditName(status string) string { return "." + filepath.Base(status) + ".audit" }

func ReadProtectionAudit(status, schedule string) (ProtectionAudit, error) {
	var audit ProtectionAudit
	path := filepath.Join(filepath.Dir(status), protectionAuditName(status))
	if !safeAbsolute(status) || filepath.Base(status) != schedule+".json" || privateDirectory(filepath.Dir(status)) != nil {
		return audit, errProtectionStatus
	}
	if err := DecodeFile(path, &audit); err != nil {
		return ProtectionAudit{}, err
	}
	if audit.State == "running" {
		err := checkProtectionWriter(path, func() error {
			var current ProtectionAudit
			if err := DecodeFile(path, &current); err != nil {
				return err
			}
			if current.State == "running" {
				return errProtectionStatus
			}
			audit = current
			return nil
		})
		if err != nil {
			return ProtectionAudit{}, err
		}
	}
	if !audit.ValidFor(schedule) {
		return ProtectionAudit{}, errProtectionStatus
	}
	return audit, nil
}

// RunProtectionAudit 独立于备份执行，在一次仓库锁内完成容量统计和保留预览。
func RunProtectionAudit(ctx context.Context, path string) (audit ProtectionAudit, retErr error) {
	var spec ProtectionSchedule
	if err := DecodeFile(path, &spec); err != nil {
		return audit, err
	}
	parent := filepath.Dir(spec.StatusFile)
	name := protectionAuditName(spec.StatusFile)
	if !safeAbsolute(spec.StatusFile) || privateDirectory(parent) != nil || filepath.Base(spec.StatusFile) != spec.Name+".json" || !supportedProtectionSource(spec.Source) {
		return audit, errProtectionStatus
	}
	for _, input := range []string{path, spec.SourceProfile, spec.TransferProfile} {
		if input == spec.StatusFile || input == filepath.Join(parent, name) {
			return audit, errProtectionStatus
		}
	}
	if spec.Missed != "latest" && spec.Missed != "skip" {
		return audit, errProtectionStatus
	}
	spec.Missed = "latest"
	slot, err := spec.latestSlot(time.Now())
	if err != nil || slot.IsZero() {
		return audit, errors.Join(errProtectionStatus, err)
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return audit, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	lock, err := lockDeliveryFile(ctx, root, protectionLockName(name), errProtectionStatus)
	if err != nil {
		return audit, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close()) }()
	audit = ProtectionAudit{Schedule: spec.Name, State: "running", CheckedAt: time.Now().UTC()}
	save := func() error {
		raw, err := json.Marshal(audit)
		if err != nil {
			return err
		}
		return replaceProtectionStatus(root, name, raw)
	}
	if err := save(); err != nil {
		return audit, err
	}
	source, err := spec.snapshotSource(spec.Name+"-"+slot.Format("20060102"), slot)
	if err == nil {
		audit.Usage, err = auditRepository(ctx, source.repository)
	}
	audit.CheckedAt = time.Now().UTC()
	audit.State = "complete"
	if err != nil {
		audit.State = "failed"
		audit.Usage = nil
	} else if audit.Usage.Unresolved > 0 {
		err = errLocalProtectionUnverified
	}
	return audit, errors.Join(err, save())
}

func auditRepository(ctx context.Context, path string) (_ *ProtectionAuditUsage, retErr error) {
	repo, err := openSnapshotRepository(ctx, path)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, repo.closeChecked()) }()
	inv, err := repo.inventory(ctx, "")
	if err != nil {
		return nil, err
	}
	summary := &ProtectionAuditUsage{Snapshots: inv.usage.Snapshots, Published: inv.usage.Bytes, Staged: inv.usage.StagedBytes, Retired: inv.usage.RetiredBytes}
	if policy := repo.policy; policy != nil {
		summary.MaxBytes, summary.MaxSnapshots = policy.MaxBytes, policy.MaxSnapshots
		summary.Retention = policy.RetainDays > 0
	}
	if summary.Retention {
		plan, err := repo.retentionInventory(ctx, time.Now(), inv)
		if err != nil {
			return nil, err
		}
		summary.Protected, summary.Unresolved, summary.Unverified = len(plan.Protected), len(plan.UnresolvedProtected), len(plan.Unverified)
		summary.Candidates, summary.Pending, summary.Blocked = len(plan.Remove), len(plan.Retired), len(plan.Blocked)
	}
	return summary, nil
}
