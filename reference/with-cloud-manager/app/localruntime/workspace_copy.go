package localruntime

import (
	"context"
	"errors"
	"strconv"
	"strings"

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
	Size   int64  `json:"size,omitempty"`
}

func (p OperationPlan) copyFingerprint() string {
	domain := "plumego.workspace.copy.v1"
	if p.Kind == workspaceMoveKind {
		domain = "plumego.workspace.move.v1"
	}
	fields := []string{domain, p.Target, p.Generation, p.Source, p.Resource, p.ArtifactSHA256}
	if p.Size != 0 {
		fields[0] = strings.TrimSuffix(domain, ".v1") + ".v2"
		fields = append(fields, strconv.FormatInt(p.Size, 10))
	}
	return digest([]byte(strings.Join(fields, "\x00")))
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
			Source: item.Source, Resource: item.Target, ArtifactSHA256: item.SHA256, Size: item.Size}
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
	return s.submitWorkspaceBatch(ctx, token, scope, connector, plans)
}

func workspaceTransferOperation(ctx context.Context, config collectorConfig, op Operation, execute bool, authorize operationGate) (state string, dispatched bool, resultErr error) {
	move := op.Plan.Kind == workspaceMoveKind
	for _, mount := range config.Workspaces {
		if mount.Name != op.Plan.Target || execute && !mount.allowsPlan(op.Plan) {
			continue
		}
		reader, err := delivery.OpenWorkspaceReader(mount.Profile)
		if err != nil {
			return "", false, operationError("workspace_open", err)
		}
		defer func() { resultErr = errors.Join(resultErr, operationError("workspace_close", reader.Close())) }()
		if !isWorkspaceGeneration(reader, op.Plan.Generation) {
			return "", false, operationError("workspace_generation", ErrConflict)
		}
		m := delivery.WorkspaceMove{ID: op.ID, Source: op.Plan.Source, Target: op.Plan.Resource, SHA256: op.Plan.ArtifactSHA256, Size: op.Plan.Size}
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
					return "", changed, operationError("workspace_move", err)
				}
				return "moved", changed, nil
			}
			published, err := reader.PublishCopy(ctx, m.Source, m.Target, m.SHA256, m.Size, gate)
			if err != nil {
				return "", published, operationError("workspace_copy", err)
			}
			return "copied", published, nil
		}
		if op.WriteAuthorizedAt != nil {
			if move {
				moved, err := reader.ObserveMove(ctx, m)
				if moved && err == nil {
					return "moved", false, nil
				}
				return "", false, operationError("workspace_readback", err)
			}
			if m.Size != 0 {
				if err := reader.VerifyUpload(ctx, m.Target, m.SHA256, m.Size); err != nil {
					return "", false, operationError("workspace_readback", err)
				}
				return "copied", false, nil
			}
			current, err := reader.FileDigest(ctx, m.Target)
			if err != nil || current != m.SHA256 {
				return "", false, operationError("workspace_readback", errors.Join(ErrConflict, err))
			}
			return "copied", false, nil
		}
		return "", false, nil
	}
	return "", false, operationError("workspace_profile", ErrMissing)
}
