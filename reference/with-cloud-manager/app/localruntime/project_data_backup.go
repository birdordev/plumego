package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"

	"with-cloud-manager/app/delivery"
)

const maxProjectDataBackups = 8

var projectDataSnapshotID = regexp.MustCompile(`^project-data-[a-f0-9]{40}$`)

type projectDataBackupProfile struct {
	Project          string `json:"project"`
	Repository       string `json:"repository"`
	AllowReclaim     bool   `json:"allow_reclaim,omitempty"`
	RestoreDirectory string `json:"restore_directory,omitempty"`
	SeedTemplate     string `json:"seed_template,omitempty"`
}

func validProjectDataBackupProfiles(cfg collectorConfig) bool {
	if len(cfg.ProjectDataBackups) > maxProjectDataBackups || len(cfg.ProjectDataBackups) > 0 && cfg.ProjectRegistry == "" {
		return false
	}
	seen := make(map[string]struct{}, len(cfg.ProjectDataBackups))
	for _, profile := range cfg.ProjectDataBackups {
		if _, duplicate := seen[profile.Project]; duplicate || !delivery.ValidNativeProjectName(profile.Project) || !cleanAbsolute(profile.Repository) ||
			profile.RestoreDirectory != "" && !cleanAbsolute(profile.RestoreDirectory) ||
			profile.SeedTemplate != "" && (profile.RestoreDirectory == "" || !slices.Contains(cfg.ProjectRegistrations, profile.SeedTemplate)) {
			return false
		}
		seen[profile.Project] = struct{}{}
	}
	return true
}

type projectDataBackupManifest struct {
	TreeSHA  string `json:"tree_sha256"`
	Snapshot string `json:"snapshot"`
}

func (m projectDataBackupManifest) valid() bool {
	return validSHA(m.TreeSHA) && projectDataSnapshotID.MatchString(m.Snapshot)
}

func prepareProjectDataBackup(ctx context.Context, cfg collectorConfig, repository string, target projectReleaseTarget, id string) (*OperationPlan, error) {
	if repository == "" || !target.valid() || target.Action != delivery.ProjectDataBackup {
		return nil, ErrConflict
	}
	actual, policy, tree, err := delivery.DescribeProjectDataBackup(ctx, cfg.ProjectRegistry, target.Name, repository, true)
	if err != nil || actual != target.ProjectReleaseDescriptor || policy != target.DataBackup {
		return nil, errors.Join(ErrConflict, err)
	}
	snapshot := delivery.ProjectDataSnapshotID(id)
	intent := delivery.ProjectDataBackupIntent(actual, policy, tree, snapshot)
	raw, err := json.Marshal(projectReleaseManifest{Target: target, IntentSHA: intent.SHA256, PreviousState: "retired",
		DataBackup: &projectDataBackupManifest{TreeSHA: tree, Snapshot: snapshot}})
	if err != nil {
		return nil, err
	}
	plan := projectReleasePlan(intent)
	plan.Manifest = string(raw)
	plan.SHA256 = plan.projectReleaseFingerprint()
	if !plan.valid() {
		return nil, ErrConflict
	}
	return &plan, nil
}

func (p OperationPlan) acceptsProjectDataBackupEvidence(receipt OperationReceipt) bool {
	expect := p.Kind == projectReleaseKind && p.Action == delivery.ProjectDataBackup && receipt.Status == operationSucceeded
	if !expect {
		return receipt.ProjectDataBackup == nil
	}
	m, ok := p.projectReleaseManifest()
	return ok && m.DataBackup != nil && receipt.ProjectDataBackup != nil && receipt.ProjectDataBackup.Valid() &&
		receipt.ProjectDataBackup.ID == m.DataBackup.Snapshot
}

func projectDataBackupOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool, *delivery.ProjectDataBackupEvidence, error) {
	m, valid := op.Plan.projectReleaseManifest()
	if !valid || m.DataBackup == nil || m.DataBackup.Snapshot != delivery.ProjectDataSnapshotID(op.ID) || cfg.ProjectRegistry == "" {
		return "", false, nil, operationError("plan", ErrInvalid)
	}
	if execute && (!cfg.ProjectReleaseConsole || gate == nil) {
		return "", false, nil, operationError("authorization", ErrConflict)
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return "", false, nil, nil
	}
	for _, profile := range cfg.ProjectDataBackups {
		if profile.Project != op.Plan.Target {
			continue
		}
		proof, sent, err := delivery.ExecuteProjectDataBackup(ctx, cfg.ProjectRegistry, profile.Repository, op.ID,
			m.Target.ProjectReleaseDescriptor, m.Target.DataBackup, m.DataBackup.TreeSHA, m.IntentSHA, execute, gate)
		if proof != nil {
			return "data_backed_up", sent, proof, err
		}
		return "", sent, nil, err
	}
	return "", false, nil, operationError("profile", ErrMissing)
}
