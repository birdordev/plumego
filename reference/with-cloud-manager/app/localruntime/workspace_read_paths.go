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
	Writers    workspaceReaderIDs `json:"writers,omitzero"`
	Reviewers  workspaceReaderIDs `json:"reviewers,omitzero"`
	Generation string             `json:"generation"`
	Paths      workspaceReadPaths `json:"paths,omitzero"`
	Readers    workspaceReaderIDs `json:"readers,omitzero"`
}

func decodeWorkspaceReadScope(raw []byte) (workspaceReadScopeEntry, error) {
	if len(raw) == 0 {
		return workspaceReadScopeEntry{}, nil
	}
	var entry workspaceReadScopeEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return workspaceReadScopeEntry{}, err
	}
	if !entry.valid() {
		return workspaceReadScopeEntry{}, ErrInvalid
	}
	return entry, nil
}

func (entry workspaceReadScopeEntry) valid() bool {
	return validSHA(entry.Generation) && (entry.Paths != nil || entry.Readers != nil || entry.Writers != nil || entry.Reviewers != nil)
}

const currentWorkspaceReadScope = `EXISTS (SELECT FROM cmp_local_workspace_catalogs w
	WHERE (w.tenant_id,w.project_id,w.connector_id)=(r.tenant_id,r.project_id,r.connector_id)
	AND COALESCE(` + workspaceCatalogScopes + `->(r.input->>'workspace')->>'generation',w.sources->>(r.input->>'workspace'))=r.input->>'generation'
	AND r.read_scope IS NOT DISTINCT FROM (` + workspaceCatalogScopes + `->(r.input->>'workspace')))`

func lockWorkspaceReadScope(ctx context.Context, tx *sql.Tx, actor identity.Scope, member identity.Membership, connector string, input WorkspaceReadInput) ([]byte, error) {
	var raw []byte
	var generation string
	admin := member.Role == "admin"
	err := tx.QueryRowContext(ctx, `SELECT `+workspaceCatalogScopes+`->$4::text,
		COALESCE(`+workspaceCatalogScopes+`->$4::text->>'generation',w.sources->>$4::text,'')
		FROM cmp_local_workspace_catalogs w JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
		WHERE (w.tenant_id,w.project_id,w.connector_id)=($1,$2,$3)
		AND w.observed_at>statement_timestamp()-interval '90 seconds' AND c.revoked_at IS NULL
		FOR SHARE OF w`, actor.Tenant, actor.Project, connector, input.Workspace).Scan(&raw, &generation)
	if errors.Is(err, sql.ErrNoRows) {
		if !admin {
			return nil, identity.ErrForbidden
		}
		return nil, ErrConflict
	}
	if err != nil {
		return nil, err
	}
	entry, err := decodeWorkspaceReadScope(raw)
	if err != nil {
		return nil, err
	}
	if !entry.Readers.allows(actor.Principal, admin) {
		return nil, identity.ErrForbidden
	}
	if generation != input.Generation || !entry.Paths.allowsRequest(input) {
		return nil, ErrConflict
	}
	return raw, nil
}
