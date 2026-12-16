package localruntime

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const WorkspaceRecycleMigration = "0398_local_workspace_recycle"
const workspaceRecycleKind = "workspace-recycle"
const workspaceBatchLimit = 20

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
	Size   int64  `json:"size,omitempty"`
}

func (batch WorkspaceRecycleBatch) plans() ([]OperationInput, bool) {
	if (batch.Action != "trash" && batch.Action != "restore") || len(batch.Items) == 0 || len(batch.Items) > workspaceBatchLimit {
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
			Generation: batch.Generation, ArtifactSHA256: item.SHA256, Origin: origin, Size: item.Size}
		p.SHA256 = p.recycleFingerprint()
		if !p.valid() {
			return nil, false
		}
		plans = append(plans, OperationInput{ID: item.ID, Plan: p})
	}
	return plans, true
}

func (p OperationPlan) recycleFingerprint() string {
	fields := []string{"plumego.workspace.recycle.v1", p.Target, p.Generation, p.Action, p.Resource, p.ArtifactSHA256, p.Origin}
	if p.Size != 0 {
		fields[0] = "plumego.workspace.recycle.v2"
		fields = append(fields, strconv.FormatInt(p.Size, 10))
	}
	return digest([]byte(strings.Join(fields, "\x00")))
}

func (s Store) SubmitWorkspaceRecycle(ctx context.Context, token string, scope identity.Scope, connector string,
	batch WorkspaceRecycleBatch,
) (OperationPage, error) {
	plans, valid := batch.plans()
	if !valid {
		return OperationPage{}, ErrInvalid
	}
	return s.submitWorkspaceBatch(ctx, token, scope, connector, plans)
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

func workspaceRecycleOperation(ctx context.Context, config collectorConfig, op Operation, execute bool, authorize operationGate) (_ string, _ bool, retErr error) {
	if op.Plan.Action == "trash" && op.Plan.Origin != op.ID {
		return "", false, operationError("workspace_recycle_origin", ErrConflict)
	}
	for _, mount := range config.Workspaces {
		if mount.Name != op.Plan.Target || execute && !mount.allowsPlan(op.Plan) {
			continue
		}
		reader, err := delivery.OpenWorkspaceReader(mount.Profile)
		if err != nil {
			return "", false, operationError("workspace_open", err)
		}
		defer func() { retErr = errors.Join(retErr, operationError("workspace_close", reader.Close())) }()
		if !isWorkspaceGeneration(reader, op.Plan.Generation) {
			return "", false, operationError("workspace_generation", ErrConflict)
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
		state, dispatched, err := reader.Recycle(ctx, delivery.WorkspaceBatchPlan{Action: op.Plan.Action, Items: []delivery.WorkspaceBatchItem{{
			Target: op.Plan.Resource, TrashID: strings.ReplaceAll(op.Plan.Origin, "-", ""), SHA256: op.Plan.ArtifactSHA256,
		}}}, op.Plan.Size, gate)
		return state, dispatched, operationError("workspace_recycle", err)
	}
	return "", false, operationError("workspace_profile", ErrMissing)
}
