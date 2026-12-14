package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const WorkspaceReadPathsMigration = "0442_local_workspace_read_paths"

type workspaceReadPaths []string

func (paths *workspaceReadPaths) UnmarshalJSON(raw []byte) error {
	var decoded []string
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return err
	}
	if decoded == nil || len(decoded) != 0 && !validWorkspacePrefixes(decoded) {
		return ErrInvalid
	}
	slices.Sort(decoded)
	*paths = decoded
	return nil
}

func (paths workspaceReadPaths) allowsFile(path string) bool {
	return paths == nil || workspacePrefixAllows(paths, path)
}

func (paths workspaceReadPaths) allowsDirectory(path string) bool {
	if path == "." {
		return paths == nil || len(paths) != 0
	}
	if !delivery.ValidWorkspacePath(path) {
		return false
	}
	return paths.allowsFile(path) || slices.ContainsFunc(paths, func(prefix string) bool {
		return strings.HasPrefix(prefix, path+"/")
	})
}

func (paths workspaceReadPaths) allowsRequest(input WorkspaceReadInput) bool {
	if input.Action == "list" {
		return paths.allowsDirectory(input.Path)
	}
	return paths.allowsFile(input.Path)
}

func (paths workspaceReadPaths) allowsOperation(p OperationPlan) bool {
	if paths == nil {
		return true
	}
	switch p.Action {
	case "edit", "trash", "restore":
		return paths.allowsFile(p.Resource)
	case "copy", "move":
		return paths.allowsFile(p.Source)
	case "archive", "extract":
		files := p.archiveFiles()
		return len(files) != 0 && !slices.ContainsFunc(files, func(file delivery.WorkspaceArchiveFile) bool {
			return !paths.allowsFile(file.Path)
		})
	case "upload":
		return true
	default:
		return false
	}
}

type workspaceReadScopeEntry struct {
	Generation string             `json:"generation"`
	Paths      workspaceReadPaths `json:"paths"`
}

func decodeWorkspaceReadScope(raw []byte) (workspaceReadScopeEntry, error) {
	if len(raw) == 0 {
		return workspaceReadScopeEntry{}, nil
	}
	var entry workspaceReadScopeEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return workspaceReadScopeEntry{}, err
	}
	if !validSHA(entry.Generation) || entry.Paths == nil {
		return workspaceReadScopeEntry{}, ErrInvalid
	}
	return entry, nil
}

const currentWorkspaceReadScope = `EXISTS (SELECT FROM cmp_local_workspace_catalogs w
	WHERE (w.tenant_id,w.project_id,w.connector_id)=(r.tenant_id,r.project_id,r.connector_id)
	AND COALESCE(w.read_scopes->(r.input->>'workspace')->>'generation',w.sources->>(r.input->>'workspace'))=r.input->>'generation'
	AND r.read_scope IS NOT DISTINCT FROM (w.read_scopes->(r.input->>'workspace')))`

func lockWorkspaceReadScope(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, input WorkspaceReadInput) ([]byte, error) {
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT w.read_scopes->$4::text FROM cmp_local_workspace_catalogs w
		JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
		WHERE (w.tenant_id,w.project_id,w.connector_id)=($1,$2,$3) AND `+workspaceSiteKeyCondition+`
		FOR SHARE OF w`, scope.Tenant, scope.Project, connector, input.Workspace, input.Generation).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrConflict
	}
	if err != nil {
		return nil, err
	}
	entry, err := decodeWorkspaceReadScope(raw)
	if err != nil {
		return nil, err
	}
	if !entry.Paths.allowsRequest(input) {
		return nil, ErrConflict
	}
	return raw, nil
}
