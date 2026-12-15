package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const projectDataReclaimNotStarted = "data_reclaim_not_started"

type projectDataReclaimSource struct {
	Operation string                             `json:"operation"`
	Snapshot  delivery.ProjectDataBackupEvidence `json:"snapshot"`
}

func (s projectDataReclaimSource) valid() bool {
	return workspaceJobID.MatchString(s.Operation) && s.Snapshot.Valid() &&
		s.Snapshot.ID == delivery.ProjectDataSnapshotID(s.Operation)
}

type projectDataReclaimManifest struct {
	Source projectDataReclaimSource        `json:"source"`
	Plan   delivery.ProjectDataReclaimPlan `json:"plan"`
}

func (m projectDataReclaimManifest) matches(target projectReleaseTarget) bool {
	return m.Source.valid() && m.Plan.Valid() && m.Plan.Project == target.Name && m.Plan.HostSHA == target.HostSHA256 &&
		m.Plan.Policy == target.DataBackup && m.Plan.Snapshot == m.Source.Snapshot
}

func prepareProjectDataReclaim(ctx context.Context, cfg collectorConfig, repository string, target projectReleaseTarget, source projectDataReclaimSource) (*OperationPlan, error) {
	if repository == "" || !source.valid() || !target.valid() || target.Action != delivery.ProjectDataReclaim {
		return nil, ErrConflict
	}
	actual, policy, _, err := delivery.DescribeProjectDataBackup(ctx, cfg.ProjectRegistry, target.Name, repository, false)
	if err != nil || actual != target.ProjectReleaseDescriptor || policy != target.DataBackup {
		return nil, errors.Join(ErrConflict, err)
	}
	preview, err := delivery.PlanProjectDataReclaim(ctx, cfg.ProjectRegistry, repository, target.Name, source.Snapshot.ID, source.Snapshot.ManifestSHA256)
	reclaim := projectDataReclaimManifest{Source: source, Plan: preview}
	if err != nil || !reclaim.matches(target) || time.Now().Before(preview.ProtectUntil) {
		return nil, errors.Join(ErrConflict, err)
	}
	raw, err := json.Marshal(projectReleaseManifest{Target: target, IntentSHA: preview.SHA256, PreviousState: "retired", DataReclaim: &reclaim})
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

func checkProjectReleaseReferences(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, manifest projectReleaseManifest) error {
	if manifest.DataSeed != nil {
		return checkProjectDataSeedSource(ctx, tx, scope, connector, manifest.Target, manifest.DataSeed.Source)
	}
	if manifest.DataReclaim != nil {
		return checkProjectDataReclaimBackup(ctx, tx, scope, connector, manifest)
	}
	if restore := manifest.DataRestore; restore != nil {
		_, err := readProjectDataReclaimBackup(ctx, tx, scope, connector, manifest.Target, restore.Source)
		if err != nil {
			return err
		}
		return checkProjectRestoreReference(ctx, tx, restore.Plan.ReferenceAt)
	}
	return checkProjectArtifactUpload(ctx, tx, scope, connector, manifest)
}

func checkProjectReleaseInput(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string,
	targets projectReleaseTargets, input projectReleasePreflightInput,
) error {
	if input.DataSeed != nil {
		return checkProjectDataSeedSource(ctx, tx, scope, connector, targets[input.Profile], input.DataSeed.Source)
	}
	if input.DataRestore != nil {
		_, err := readProjectDataReclaimBackup(ctx, tx, scope, connector, targets[input.Profile], input.DataRestore.Source)
		if err != nil {
			return err
		}
		return checkProjectRestoreReference(ctx, tx, input.DataRestore.ReferenceAt)
	}
	if input.DataReclaim == nil {
		return nil
	}
	_, err := readProjectDataReclaimBackup(ctx, tx, scope, connector, targets[input.Profile], *input.DataReclaim)
	return err
}

func checkProjectRestoreReference(ctx context.Context, tx *sql.Tx, reference time.Time) error {
	var eligible bool
	if err := tx.QueryRowContext(ctx, "SELECT $1::timestamptz <= statement_timestamp()", reference).Scan(&eligible); err != nil {
		return err
	}
	if !eligible {
		return ErrConflict
	}
	return nil
}

func checkProjectDataReclaimBackup(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, manifest projectReleaseManifest) error {
	reclaim := manifest.DataReclaim
	backup, err := readProjectDataReclaimBackup(ctx, tx, scope, connector, manifest.Target, reclaim.Source)
	if err != nil {
		return err
	}
	if backup.TreeSHA != reclaim.Plan.TreeSHA {
		return ErrConflict
	}
	var eligible bool
	if err := tx.QueryRowContext(ctx, "SELECT statement_timestamp() >= $1::timestamptz", reclaim.Plan.ProtectUntil).Scan(&eligible); err != nil {
		return err
	}
	if !eligible {
		return ErrConflict
	}
	return nil
}

func readProjectDataReclaimBackup(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string,
	target projectReleaseTarget, source projectDataReclaimSource,
) (projectDataBackupManifest, error) {
	op, err := readOperation(ctx, tx, scope, connector, source.Operation)
	if errors.Is(err, ErrMissing) {
		return projectDataBackupManifest{}, ErrConflict
	}
	if err != nil {
		return projectDataBackupManifest{}, err
	}
	backup, valid := op.Plan.projectReleaseManifest()
	if !valid || backup.DataBackup == nil || op.Plan.Target != target.Name ||
		backup.Target.HostSHA256 != target.HostSHA256 || backup.Target.DataBackup != target.DataBackup ||
		op.Status != operationSucceeded || op.WriteAuthorizedAt == nil ||
		op.Receipt == nil || op.Receipt.Status != operationSucceeded || !op.Plan.acceptsReceipt(*op.Receipt) ||
		op.Receipt.ProjectDataBackup == nil || *op.Receipt.ProjectDataBackup != source.Snapshot {
		return projectDataBackupManifest{}, ErrConflict
	}
	return *backup.DataBackup, nil
}

func projectDataReclaimOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool, error) {
	m, valid := op.Plan.projectReleaseManifest()
	if !valid || m.DataReclaim == nil || cfg.ProjectRegistry == "" {
		return "", false, operationError("plan", ErrInvalid)
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return "", false, nil
	}
	for _, profile := range cfg.ProjectDataBackups {
		if profile.Project != op.Plan.Target {
			continue
		}
		enabled := profile.AllowReclaim && cfg.ProjectReleaseConsole
		var authorize operationGate
		if execute {
			if !enabled || gate == nil {
				return "", false, operationError("authorization", ErrConflict)
			}
			authorize = func(ctx context.Context) error {
				actual, policy, _, err := delivery.DescribeProjectDataBackup(ctx, cfg.ProjectRegistry, profile.Project, profile.Repository, false)
				if err != nil || actual != m.Target.ProjectReleaseDescriptor || policy != m.Target.DataBackup {
					return errors.Join(ErrConflict, err)
				}
				return gate(ctx)
			}
		}
		complete, sent, err := delivery.ExecuteProjectDataReclaim(ctx, cfg.ProjectRegistry, profile.Repository, op.ID, m.DataReclaim.Plan, enabled, authorize)
		if errors.Is(err, delivery.ErrProjectDataReclaimNotStarted) && !execute {
			return projectDataReclaimNotStarted, false, nil
		}
		if complete {
			return "data_reclaimed", sent, err
		}
		return "", sent, err
	}
	return "", false, operationError("profile", ErrMissing)
}

func (p OperationPlan) projectDataOperation() bool {
	return p.Kind == projectReleaseKind && (p.Action == delivery.ProjectDataBackup || p.Action == delivery.ProjectDataReclaim || p.Action == delivery.ProjectDataRestore || p.Action == delivery.ProjectDataSeed)
}
