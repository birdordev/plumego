package localruntime

import (
	"context"
	"database/sql"
	"strings"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const WorkspaceRecycleMigration = "0398_local_workspace_recycle"
const workspaceRecycleKind = "workspace-recycle"
const workspaceRecycleLimit = 20

type WorkspaceRecycleBatch struct {
	Workspace  string                 `json:"workspace"`
	Generation string                 `json:"generation"`
	Action     string                 `json:"action"`
	Items      []WorkspaceRecycleItem `json:"items"`
}

type WorkspaceRecycleItem struct {
	ID     string `json:"id"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Origin string `json:"origin,omitempty"`
}

func (batch WorkspaceRecycleBatch) plans() ([]OperationInput, bool) {
	if (batch.Action != "trash" && batch.Action != "restore") || len(batch.Items) == 0 || len(batch.Items) > workspaceRecycleLimit {
		return nil, false
	}
	ids := make(map[string]bool, len(batch.Items))
	paths := make(map[string]bool, len(batch.Items))
	plans := make([]OperationInput, 0, len(batch.Items))
	for _, item := range batch.Items {
		if !workspaceJobID.MatchString(item.ID) || ids[item.ID] || paths[item.Path] ||
			(batch.Action == "trash" && item.Origin != "") || (batch.Action == "restore" && item.Origin == item.ID) {
			return nil, false
		}
		ids[item.ID], paths[item.Path] = true, true
		origin := item.Origin
		if batch.Action == "trash" {
			origin = item.ID
		}
		p := OperationPlan{Kind: workspaceRecycleKind, Action: batch.Action, Target: batch.Workspace, Resource: item.Path,
			Generation: batch.Generation, ArtifactSHA256: item.SHA256, Origin: origin}
		p.SHA256 = p.recycleFingerprint()
		if !p.valid() {
			return nil, false
		}
		plans = append(plans, OperationInput{ID: item.ID, Plan: p})
	}
	return plans, true
}

func (p OperationPlan) recycleFingerprint() string {
	return digest([]byte(strings.Join([]string{"plumego.workspace.recycle.v1", p.Target, p.Generation,
		p.Action, p.Resource, p.ArtifactSHA256, p.Origin}, "\x00")))
}

func (s Store) SubmitWorkspaceRecycle(ctx context.Context, token string, scope identity.Scope, connector string,
	batch WorkspaceRecycleBatch,
) (OperationPage, error) {
	plans, valid := batch.plans()
	if !valid {
		return OperationPage{}, ErrInvalid
	}
	result := OperationPage{Items: make([]Operation, 0, len(plans))}
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		if err := checkWorkspaceRecycleReady(ctx, tx, scope, connector, plans[0].Plan); err != nil {
			return err
		}
		for _, input := range plans {
			if input.Plan.Action == "restore" {
				if err := verifyWorkspaceRecycleOrigin(ctx, tx, scope, connector, input.Plan); err != nil {
					return err
				}
			}
			op, _, err := insertLocalOperation(ctx, tx, actor, connector, input)
			if err != nil {
				return err
			}
			result.Items = append(result.Items, op)
		}
		return nil
	})
	return result, err
}

func verifyWorkspaceRecycleOrigin(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, p OperationPlan) error {
	prev, err := readOperation(ctx, tx, scope, connector, p.Origin)
	if err != nil {
		return err
	}
	want := p
	want.Action = "trash"
	want.SHA256 = want.recycleFingerprint()
	if prev.Plan != want || prev.Status != operationSucceeded || prev.Receipt == nil || prev.Receipt.State != "trashed" {
		return ErrConflict
	}
	return nil
}

func checkWorkspaceRecycleReady(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, p OperationPlan) error {
	var enabled bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM cmp_local_workspace_catalogs w
		JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
		WHERE (w.tenant_id,w.project_id,w.connector_id)=($1,$2,$3) AND `+workspaceSiteKeyCondition+`
		AND w.recycle_sources->>$4::text='true')`, scope.Tenant, scope.Project, connector, p.Target, p.Generation).Scan(&enabled)
	if err == nil && !enabled {
		return ErrConflict
	}
	return err
}

func workspaceRecycleOperation(ctx context.Context, config collectorConfig, op Operation, execute bool, authorize operationGate) (string, bool) {
	if op.Plan.Action == "trash" && op.Plan.Origin != op.ID {
		return "", false
	}
	for _, mount := range config.Workspaces {
		if mount.Name != op.Plan.Target || !mount.AllowRecycle {
			continue
		}
		reader, err := delivery.OpenWorkspaceReader(mount.Profile)
		if err != nil {
			return "", false
		}
		defer func() { _ = reader.Close() }()
		if !isWorkspaceGeneration(reader, op.Plan.Generation) {
			return "", false
		}
		var gate func(context.Context) error
		if execute && authorize != nil {
			gate = func(call context.Context) error {
				if !isWorkspaceGeneration(reader, op.Plan.Generation) {
					return errObservation
				}
				return authorize(call)
			}
		}
		return reader.Recycle(ctx, delivery.WorkspaceBatchPlan{Action: op.Plan.Action, Items: []delivery.WorkspaceBatchItem{{
			Target: op.Plan.Resource, TrashID: strings.ReplaceAll(op.Plan.Origin, "-", ""), SHA256: op.Plan.ArtifactSHA256,
		}}}, gate)
	}
	return "", false
}
