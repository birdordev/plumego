package localruntime

import (
	"context"
	"database/sql"
	"strings"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const WorkspaceCopyMigration = "0400_local_workspace_copy"
const WorkspaceMoveMigration = "0402_local_workspace_move"
const workspaceCopyKind = "workspace-copy"
const workspaceMoveKind = "workspace-move"

type WorkspaceCopyBatch struct {
	Workspace  string              `json:"workspace"`
	Generation string              `json:"generation"`
	Items      []WorkspaceCopyItem `json:"items"`
}

type WorkspaceCopyItem struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Target string `json:"target"`
	SHA256 string `json:"sha256"`
}

func (p OperationPlan) copyFingerprint() string {
	domain := "plumego.workspace.copy.v1"
	if p.Kind == workspaceMoveKind {
		domain = "plumego.workspace.move.v1"
	}
	return digest([]byte(strings.Join([]string{domain, p.Target, p.Generation,
		p.Source, p.Resource, p.ArtifactSHA256}, "\x00")))
}

func (batch WorkspaceCopyBatch) plans(move bool) ([]OperationInput, bool) {
	if len(batch.Items) == 0 || len(batch.Items) > workspaceBatchLimit {
		return nil, false
	}
	ids := make(map[string]bool, len(batch.Items))
	targets := make(map[string]bool, len(batch.Items))
	for _, item := range batch.Items {
		if !workspaceJobID.MatchString(item.ID) || ids[item.ID] || targets[item.Target] {
			return nil, false
		}
		ids[item.ID], targets[item.Target] = true, true
	}
	plans := make([]OperationInput, 0, len(batch.Items))
	kind, action := workspaceCopyKind, "copy"
	if move {
		kind, action = workspaceMoveKind, "move"
	}
	sources := make(map[string]bool, len(batch.Items))
	for _, item := range batch.Items {
		if targets[item.Source] || move && sources[item.Source] {
			return nil, false
		}
		sources[item.Source] = true
		p := OperationPlan{Kind: kind, Action: action, Target: batch.Workspace, Generation: batch.Generation,
			Source: item.Source, Resource: item.Target, ArtifactSHA256: item.SHA256}
		p.SHA256 = p.copyFingerprint()
		if !p.valid() {
			return nil, false
		}
		plans = append(plans, OperationInput{ID: item.ID, Plan: p})
	}
	return plans, true
}

func (s Store) SubmitWorkspaceCopy(ctx context.Context, token string, scope identity.Scope, connector string, batch WorkspaceCopyBatch) (OperationPage, error) {
	return s.submitWorkspaceTransfer(ctx, token, scope, connector, batch, false)
}

func (s Store) submitWorkspaceTransfer(ctx context.Context, token string, scope identity.Scope, connector string, batch WorkspaceCopyBatch, move bool) (OperationPage, error) {
	plans, valid := batch.plans(move)
	if !valid {
		return OperationPage{}, ErrInvalid
	}
	result := OperationPage{Items: make([]Operation, 0, len(plans))}
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := lockWorkspaceWriter(ctx, tx, token, scope, connector, batch.Workspace)
		if err != nil {
			return err
		}
		if err := checkWorkspaceBatchReady(ctx, tx, scope, connector, plans); err != nil {
			return err
		}
		for _, input := range plans {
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

func workspaceTransferOperation(ctx context.Context, config collectorConfig, op Operation, execute bool, authorize operationGate) (string, bool) {
	move := op.Plan.Kind == workspaceMoveKind
	for _, mount := range config.Workspaces {
		if mount.Name != op.Plan.Target || execute && !mount.allowsPlan(op.Plan) {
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
		m := delivery.WorkspaceMove{ID: op.ID, Source: op.Plan.Source, Target: op.Plan.Resource, SHA256: op.Plan.ArtifactSHA256}
		if execute && authorize != nil {
			gate := func(call context.Context) error {
				if !isWorkspaceGeneration(reader, op.Plan.Generation) {
					return errObservation
				}
				return authorize(call)
			}
			if move {
				changed, err := reader.PublishMove(ctx, m, gate)
				if err != nil {
					return "", changed
				}
				return "moved", changed
			}
			published, err := reader.PublishCopy(ctx, op.Plan.Source, op.Plan.Resource, op.Plan.ArtifactSHA256, gate)
			if err != nil {
				return "", published
			}
			return "copied", published
		}
		if op.WriteAuthorizedAt != nil {
			if move {
				if moved, err := reader.ObserveMove(ctx, m); moved && err == nil {
					return "moved", false
				}
				return "", false
			}
			current, err := reader.FileDigest(ctx, op.Plan.Resource)
			if err == nil && current == op.Plan.ArtifactSHA256 {
				return "copied", false
			}
		}
		return "", false
	}
	return "", false
}
