package localruntime

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/identity"
)

const WorkspaceWriteMembersMigration = "0444_local_workspace_write_members"

const workspaceCatalogScopes = "(w.read_scopes || w.reader_scopes || w.managed_scopes)"

func workspaceMemberScope(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector, workspace string) (workspaceReadScopeEntry, error) {
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT `+workspaceCatalogScopes+`->$4::text
		FROM cmp_local_workspace_catalogs w WHERE (w.tenant_id,w.project_id,w.connector_id)=($1,$2,$3)`,
		scope.Tenant, scope.Project, connector, workspace).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return workspaceReadScopeEntry{}, nil
	}
	if err != nil {
		return workspaceReadScopeEntry{}, err
	}
	return decodeWorkspaceReadScope(raw)
}

func checkWorkspaceWriter(ctx context.Context, tx *sql.Tx, actor identity.Scope, connector, workspace string) (identity.Membership, error) {
	return authorizeWorkspaceWriter(ctx, tx, actor, connector, workspace, false)
}

func authorizeWorkspaceWriter(ctx context.Context, tx *sql.Tx, actor identity.Scope, connector, workspace string, readsExistingFiles bool) (identity.Membership, error) {
	member, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Execute)
	if err != nil {
		return member, err
	}
	entry, err := workspaceMemberScope(ctx, tx, actor, connector, workspace)
	if err != nil {
		return member, err
	}
	admin := member.Role == "admin"
	if !entry.Writers.allows(actor.Principal, admin) || readsExistingFiles && !entry.Readers.allows(actor.Principal, admin) {
		return identity.Membership{}, identity.ErrForbidden
	}
	return member, nil
}

func lockWorkspaceWriter(ctx context.Context, tx *sql.Tx, token string, scope identity.Scope, connector, workspace string) (identity.Scope, error) {
	actor, err := identity.LockProjectPermission(ctx, tx, token, scope, identity.Execute)
	if err != nil {
		return actor, err
	}
	_, err = authorizeWorkspaceWriter(ctx, tx, actor, connector, workspace, true)
	return actor, err
}

func checkWorkspaceApproval(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, op Operation, reviewer string) error {
	entry, err := workspaceMemberScope(ctx, tx, scope, connector, op.Plan.Target)
	if err != nil {
		return err
	}
	// 检查名单前，调用者已验证当前主体具备独立的项目审批权限。
	if !entry.Reviewers.allows(reviewer, true) {
		return identity.ErrForbidden
	}
	scope.Principal = op.Requester
	_, err = authorizeWorkspaceWriter(ctx, tx, scope, connector, op.Plan.Target, op.Plan.Action != "upload")
	return err
}
