package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
)

const projectDataRestored = "data_restored"
const projectDataRestoreNotPublished = "data_restore_not_published"

const maxProjectRestoreObjectiveMS = 1<<53 - 1

type projectRestoreObjectives struct {
	MaxRPOMS *int64 `json:"max_rpo_ms"`
	MaxRTOMS int64  `json:"max_rto_ms"`
}

func (o *projectRestoreObjectives) valid() bool {
	return o == nil || o.MaxRPOMS != nil && *o.MaxRPOMS >= 0 && *o.MaxRPOMS <= maxProjectRestoreObjectiveMS &&
		o.MaxRTOMS > 0 && o.MaxRTOMS <= maxProjectRestoreObjectiveMS
}

func (o *projectRestoreObjectives) equal(other *projectRestoreObjectives) bool {
	if o == nil || other == nil {
		return o == other
	}
	return o.valid() && other.valid() && *o.MaxRPOMS == *other.MaxRPOMS && o.MaxRTOMS == other.MaxRTOMS
}

func (o *projectRestoreObjectives) result(proof delivery.ProjectDataRestoreEvidence) string {
	if o != nil && (proof.ObservedRPOMS > *o.MaxRPOMS || proof.ObservedRTOMS > o.MaxRTOMS) {
		return recoveryObjectivesMissed
	}
	return projectDataRestored
}

type projectDataRestoreInput struct {
	Source      projectDataReclaimSource  `json:"source"`
	ReferenceAt time.Time                 `json:"reference_at"`
	Objectives  *projectRestoreObjectives `json:"objectives,omitempty"`
}

func (i projectDataRestoreInput) valid() bool {
	return i.Source.valid() && validRestoreReference(i.ReferenceAt) && i.Objectives.valid()
}

func validRestoreReference(value time.Time) bool {
	_, offset := value.Zone()
	return value.Year() >= 1970 && value.Year() <= 9999 && offset == 0
}

type projectDataRestoreManifest struct {
	Source     projectDataReclaimSource        `json:"source"`
	Plan       delivery.ProjectDataRestorePlan `json:"plan"`
	Objectives *projectRestoreObjectives       `json:"objectives,omitempty"`
}

func (m projectDataRestoreManifest) matches(target projectReleaseTarget) bool {
	return m.Source.valid() && m.Plan.Valid() && validRestoreReference(m.Plan.ReferenceAt) && m.Objectives.valid() &&
		m.Plan.Project == target.Name && m.Plan.HostSHA == target.HostSHA256 && m.Plan.Policy == target.DataBackup &&
		m.Plan.DestinationSHA == target.RestoreSHA && m.Plan.Snapshot == m.Source.Snapshot
}

func prepareProjectDataRestore(ctx context.Context, cfg collectorConfig, profile projectDataBackupProfile,
	target projectReleaseTarget, operation string, input projectDataRestoreInput,
) (*OperationPlan, error) {
	if profile.RestoreDirectory == "" || !input.valid() || !target.valid() || target.Action != delivery.ProjectDataRestore {
		return nil, ErrConflict
	}
	actual, err := describeProjectDataRestoreTarget(ctx, cfg, profile)
	if err != nil || actual != target {
		return nil, errors.Join(ErrConflict, err)
	}
	preview, err := delivery.PlanProjectDataRestore(ctx, cfg.ProjectRegistry, profile.Repository, profile.RestoreDirectory,
		operation, target.Name, input.Source.Snapshot, input.ReferenceAt)
	restore := projectDataRestoreManifest{Source: input.Source, Plan: preview, Objectives: input.Objectives}
	if err != nil || !restore.matches(target) {
		return nil, errors.Join(ErrConflict, err)
	}
	raw, err := json.Marshal(projectReleaseManifest{Target: target, IntentSHA: preview.SHA256, PreviousState: "retired", DataRestore: &restore})
	if err != nil {
		return nil, err
	}
	plan := projectReleasePlan(delivery.ProjectReleaseIntent{Name: target.Name, Version: target.Version, Action: target.Action,
		ArtifactSHA256: target.ArtifactSHA256, BaselineSHA256: preview.SHA256})
	plan.Manifest = string(raw)
	plan.SHA256 = plan.projectReleaseFingerprint()
	if !plan.valid() {
		return nil, ErrConflict
	}
	return &plan, nil
}

func describeProjectDataRestoreTarget(ctx context.Context, cfg collectorConfig, profile projectDataBackupProfile) (projectReleaseTarget, error) {
	descriptor, policy, target, err := delivery.DescribeProjectDataRestore(ctx, cfg.ProjectRegistry, profile.Repository,
		profile.RestoreDirectory, profile.Project)
	return projectReleaseTarget{ProjectReleaseDescriptor: descriptor, Action: delivery.ProjectDataRestore, DataBackup: policy, RestoreSHA: target}, err
}

func projectDataRestoreOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool, *delivery.ProjectDataRestoreEvidence, error) {
	m, valid := op.Plan.projectReleaseManifest()
	if !valid || m.DataRestore == nil || cfg.ProjectRegistry == "" {
		return "", false, nil, operationError("plan", ErrInvalid)
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return "", false, nil, nil
	}
	for _, profile := range cfg.ProjectDataBackups {
		if profile.Project != op.Plan.Target || profile.RestoreDirectory == "" {
			continue
		}
		var authorize operationGate
		if execute {
			if !cfg.ProjectReleaseConsole || gate == nil {
				return "", false, nil, operationError("authorization", ErrConflict)
			}
			authorize = func(ctx context.Context) error {
				actual, err := describeProjectDataRestoreTarget(ctx, cfg, profile)
				if err != nil || actual != m.Target {
					return errors.Join(ErrConflict, err)
				}
				return gate(ctx)
			}
		}
		proof, sent, err := delivery.ExecuteProjectDataRestore(ctx, cfg.ProjectRegistry, profile.Repository, profile.RestoreDirectory,
			op.ID, op.Plan.SHA256, m.DataRestore.Plan, authorize)
		if !execute && err == nil && proof == nil {
			return projectDataRestoreNotPublished, false, nil, nil
		}
		if proof != nil {
			return m.DataRestore.Objectives.result(*proof), sent, proof, err
		}
		return "", sent, nil, err
	}
	return "", false, nil, operationError("profile", ErrMissing)
}

func (p OperationPlan) acceptsProjectDataRestoreEvidence(receipt OperationReceipt) bool {
	expect := p.Kind == projectReleaseKind && p.Action == delivery.ProjectDataRestore &&
		(receipt.Status == operationSucceeded || receipt.State == recoveryObjectivesMissed)
	if !expect {
		return receipt.ProjectDataRestore == nil
	}
	m, valid := p.projectReleaseManifest()
	proof := receipt.ProjectDataRestore
	return valid && m.DataRestore != nil && proof != nil && proof.ValidFor(m.DataRestore.Plan, proof.OperationID, p.SHA256) &&
		m.DataRestore.Objectives.result(*proof) == receipt.State
}
