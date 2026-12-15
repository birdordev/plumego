package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
)

const workspaceReadColumns = `r.id,r.status,r.expires_at,r.sealed`
const workspaceReadScope = `(r.tenant_id,r.project_id,r.connector_id)=($1,$2,$3)`
const workspaceRequesterActive = `EXISTS (
	SELECT FROM cmp_memberships m JOIN cmp_principals p USING (tenant_id,principal_id)
	WHERE (m.tenant_id,m.project_id,m.principal_id,m.revision)=(r.tenant_id,r.project_id,r.requester,r.requester_revision)
	  AND m.active AND p.active AND m.role IN ('admin','operator','approver','viewer')
	  AND COALESCE((r.read_scope->'readers') ? r.requester,m.role='admin'))`

func (s Store) WorkspaceCatalog(ctx context.Context, token string, scope identity.Scope, connector string) (workspaceSources, error) {
	result := workspaceSources{Items: []WorkspaceSource{}}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, actor identity.Scope) error {
		member, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.View)
		if err != nil {
			return err
		}
		admin := member.Role == "admin"
		if _, err := readConnector(ctx, tx, scope, connector); err != nil {
			return err
		}
		var raw, rawKeys, rawRecycle, rawUpload, rawCopy, rawMove, rawArchive, rawActions, rawPaths, rawScopes, rawTarGzip []byte
		err = tx.QueryRowContext(ctx, `SELECT w.sources,w.write_keys || w.policy_write_keys,w.recycle_sources,w.upload_sources,w.copy_sources,
			w.move_sources,w.archive_sources,w.write_actions,w.write_paths,`+workspaceCatalogScopes+`,w.tar_gzip_sources FROM cmp_local_workspace_catalogs w JOIN cmp_local_connectors c
			USING (tenant_id,project_id,connector_id) WHERE (w.tenant_id,w.project_id,w.connector_id)=($1,$2,$3)
			AND w.observed_at>statement_timestamp()-interval '90 seconds' AND c.revoked_at IS NULL`,
			scope.Tenant, scope.Project, connector).Scan(&raw, &rawKeys, &rawRecycle, &rawUpload, &rawCopy, &rawMove, &rawArchive, &rawActions, &rawPaths, &rawScopes, &rawTarGzip)
		if errors.Is(err, sql.ErrNoRows) {
			if !admin {
				return identity.ErrForbidden
			}
			return nil
		}
		if err != nil {
			return err
		}
		var sources map[string]string
		if err := json.Unmarshal(raw, &sources); err != nil {
			return err
		}
		var keys map[string][]byte
		if err := json.Unmarshal(rawKeys, &keys); err != nil {
			return err
		}
		var recycle map[string]bool
		if err := json.Unmarshal(rawRecycle, &recycle); err != nil {
			return err
		}
		var upload map[string]bool
		if err := json.Unmarshal(rawUpload, &upload); err != nil {
			return err
		}
		var copies map[string]bool
		if err := json.Unmarshal(rawCopy, &copies); err != nil {
			return err
		}
		var moves map[string]bool
		if err := json.Unmarshal(rawMove, &moves); err != nil {
			return err
		}
		var archives map[string]bool
		if err := json.Unmarshal(rawArchive, &archives); err != nil {
			return err
		}
		var tarGzip map[string]bool
		if err := json.Unmarshal(rawTarGzip, &tarGzip); err != nil {
			return err
		}
		var actions map[string]workspaceWriteActions
		if err := json.Unmarshal(rawActions, &actions); err != nil {
			return err
		}
		var pathPolicies map[string]workspaceWritePaths
		if err := json.Unmarshal(rawPaths, &pathPolicies); err != nil {
			return err
		}
		var readScopes map[string]workspaceReadScopeEntry
		if err := json.Unmarshal(rawScopes, &readScopes); err != nil {
			return err
		}
		for name, entry := range readScopes {
			if !entry.valid() {
				return ErrInvalid
			}
			sources[name] = entry.Generation
		}
		for name, generation := range sources {
			entry := readScopes[name]
			canRead := entry.Readers.allows(actor.Principal, admin)
			canWrite := (admin || member.Role == "operator") && entry.Writers.allows(actor.Principal, admin)
			if !canRead && !canWrite {
				continue
			}
			item := WorkspaceSource{Name: name, Generation: generation, ReadPaths: entry.Paths}
			if !canRead {
				item.ReadPaths = workspaceReadPaths{}
			}
			if !canWrite {
				result.Items = append(result.Items, item)
				continue
			}
			item.WritePublicKey = keys[name]
			item.Recycle, item.Upload, item.Copy, item.Move, item.Archive =
				recycle[name], upload[name], copies[name], moves[name], archives[name]
			item.ArchiveTarGzip = tarGzip[name]
			if policy, explicit := actions[name]; explicit {
				item.WriteActions = &policy
			}
			if paths, restricted := pathPolicies[name]; restricted {
				granted := make(workspaceWriteActions, 0, len(paths))
				for action := range paths {
					granted = append(granted, action)
				}
				slices.Sort(granted)
				item.WriteActions, item.WritePaths = &granted, paths
			}
			if canRead || len(item.WritePublicKey) != 0 || item.WriteActions != nil ||
				item.Recycle || item.Upload || item.Copy || item.Move || item.Archive {
				result.Items = append(result.Items, item)
			}
		}
		if !admin && len(result.Items) == 0 {
			return identity.ErrForbidden
		}
		slices.SortFunc(result.Items, func(a, b WorkspaceSource) int { return strings.Compare(a.Name, b.Name) })
		return nil
	})
	return result, err
}

func (s Store) RequestWorkspaceRead(ctx context.Context, token string, scope identity.Scope, connector string, input WorkspaceReadInput) (WorkspaceReadState, error) {
	var result WorkspaceReadState
	if !input.valid() {
		return result, ErrInvalid
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return result, err
	}
	err = dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectPermission(ctx, tx, token, scope, identity.View)
		if err != nil {
			return err
		}
		member, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.View)
		if err != nil {
			return err
		}
		readScope, err := lockWorkspaceReadScope(ctx, tx, actor, member, connector, input)
		if err != nil {
			return err
		}
		args := []any{scope.Tenant, scope.Project, connector, input.ID, actor.Principal, member.Revision, raw, readScope}
		var same bool
		row := tx.QueryRowContext(ctx, `SELECT `+workspaceReadColumns+`,
			(r.requester,r.requester_revision,r.input)=($5,$6,$7::jsonb) AND r.read_scope IS NOT DISTINCT FROM $8::jsonb
			FROM cmp_local_workspace_reads r JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
			WHERE `+workspaceReadScope+` AND r.id=$4 AND r.expires_at>statement_timestamp() AND c.revoked_at IS NULL`, args...)
		result, err = scanWorkspaceRead(row, &same)
		if err == nil {
			if !same {
				return ErrConflict
			}
			return nil
		}
		if !errors.Is(err, ErrMissing) {
			return err
		}
		row = tx.QueryRowContext(ctx, `INSERT INTO cmp_local_workspace_reads AS r
			(tenant_id,project_id,connector_id,id,requester,requester_revision,input,read_scope,status,expires_at)
			SELECT $1,$2,$3,$4,$5,$6,$7::jsonb,$8::jsonb,'pending',statement_timestamp()+interval '3 minutes'
			WHERE (SELECT count(*) FROM cmp_local_workspace_reads WHERE (tenant_id,project_id)=($1,$2)
				AND expires_at>statement_timestamp())<32
			ON CONFLICT DO NOTHING RETURNING `+workspaceReadColumns, args...)
		result, err = scanWorkspaceRead(row)
		if errors.Is(err, ErrMissing) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		return recordChange(ctx, tx, actor, result.ID, "workspace_read_requested")
	})
	return result, err
}

func (s Store) WorkspaceRead(ctx context.Context, token string, scope identity.Scope, connector, id string) (WorkspaceReadState, error) {
	var result WorkspaceReadState
	if !workspaceJobID.MatchString(id) {
		return result, ErrInvalid
	}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, actor identity.Scope) error {
		member, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.View)
		if err != nil {
			return err
		}
		row := tx.QueryRowContext(ctx, `SELECT `+workspaceReadColumns+`
			FROM cmp_local_workspace_reads r JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
			WHERE `+workspaceReadScope+` AND (r.id,r.requester,r.requester_revision)=($4,$5,$6)
			AND r.expires_at>statement_timestamp() AND c.revoked_at IS NULL AND `+currentWorkspaceReadScope+` AND `+workspaceRequesterActive,
			scope.Tenant, scope.Project, connector, id, actor.Principal, member.Revision)
		result, err = scanWorkspaceRead(row)
		if errors.Is(err, ErrMissing) && member.Role != "admin" {
			return identity.ErrForbidden
		}
		return err
	})
	return result, err
}

func (s Store) releaseWorkspaceRead(ctx context.Context, token string, scope identity.Scope, connector, id string) error {
	if !workspaceJobID.MatchString(id) {
		return ErrInvalid
	}
	return dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectPermission(ctx, tx, token, scope, identity.View)
		if err != nil {
			return err
		}
		member, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.View)
		if err != nil {
			return err
		}
		deleted, err := tx.ExecContext(ctx, `DELETE FROM cmp_local_workspace_reads r WHERE `+workspaceReadScope+`
			AND (r.id,r.requester,r.requester_revision)=($4,$5,$6) AND r.input->>'action' IN ('range','digest')`,
			scope.Tenant, scope.Project, connector, id, actor.Principal, member.Revision)
		if err != nil || member.Role == "admin" {
			return err
		}
		count, err := deleted.RowsAffected()
		if err == nil && count == 0 {
			return identity.ErrForbidden
		}
		return err
	})
}

func scanWorkspaceRead(row interface{ Scan(...any) error }, extra ...any) (WorkspaceReadState, error) {
	var state WorkspaceReadState
	var raw []byte
	err := row.Scan(append([]any{&state.ID, &state.Status, &state.ExpiresAt, &raw}, extra...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return WorkspaceReadState{}, ErrMissing
	}
	if err == nil && len(raw) != 0 {
		err = json.Unmarshal(raw, &state.Sealed)
	}
	return state, err
}
