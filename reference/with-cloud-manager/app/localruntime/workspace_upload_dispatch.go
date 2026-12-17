package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
)

func (s Store) SubmitWorkspaceUpload(ctx context.Context, token string, scope identity.Scope, connector, id string) (Operation, error) {
	var result Operation
	if !workspaceJobID.MatchString(id) {
		return result, ErrInvalid
	}
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, revision, err := lockWorkspaceUploadActor(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		record, err := readWorkspaceUpload(ctx, tx, scope, connector, id)
		if errors.Is(err, ErrMissing) {
			result, err = readSubmittedWorkspaceUpload(ctx, tx, actor, connector, id)
			return err
		}
		if err != nil {
			return err
		}
		if !record.owned(actor, revision) {
			return ErrMissing
		}
		if _, err := checkWorkspaceWriter(ctx, tx, actor, connector, record.manifest.Workspace); err != nil {
			return err
		}
		if record.Queued {
			return ErrConflict
		}
		operation, err := record.manifest.operation()
		if err != nil {
			return err
		}
		if record.Submitted {
			result, err = readOperation(ctx, tx, scope, connector, id)
			if err == nil && (result.Plan != operation.Plan || result.Requester != actor.Principal) {
				return ErrConflict
			}
			return err
		}
		key, err := currentWorkspaceUploadKey(ctx, tx, scope, connector, record.manifest)
		if err != nil {
			return err
		}
		if record.NextOffset != record.manifest.Size || record.siteKey != key {
			return ErrConflict
		}
		var created bool
		result, created, err = insertLocalOperation(ctx, tx, actor, connector, operation)
		if err != nil {
			return err
		}
		if !created {
			return ErrConflict
		}
		_, err = tx.ExecContext(ctx, `UPDATE cmp_local_workspace_uploads SET submitted=true
			WHERE `+workspaceUploadKey, scope.Tenant, scope.Project, connector, id)
		return err
	})
	return result, err
}

func readSubmittedWorkspaceUpload(ctx context.Context, tx *sql.Tx, actor identity.Scope, connector, id string) (Operation, error) {
	result, err := scanOperation(tx.QueryRowContext(ctx, `SELECT `+operationFields+` FROM cmp_local_operations`+
		operationKey+` AND requester=$5 AND plan->>'kind'=$6`,
		actor.Tenant, actor.Project, connector, id, actor.Principal, workspaceUploadKind))
	if err != nil {
		return Operation{}, err
	}
	if _, err := checkWorkspaceWriter(ctx, tx, actor, connector, result.Plan.Target); err != nil {
		return Operation{}, err
	}
	return result, nil
}

func (s Store) discardWorkspaceUpload(ctx context.Context, token string, scope identity.Scope, connector, id string, condition *uploadDiscardCondition) error {
	if !workspaceJobID.MatchString(id) {
		return ErrInvalid
	}
	return dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, revision, err := lockWorkspaceUploadActor(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		if _, err := readSubmittedWorkspaceUpload(ctx, tx, actor, connector, id); err == nil {
			return ErrConflict
		} else if !errors.Is(err, ErrMissing) {
			return err
		}
		// 追加分段、提交和撤销共用项目锁，检查后至删除前不会插入新分段。
		if condition != nil {
			record, err := readWorkspaceUpload(ctx, tx, scope, connector, id)
			if errors.Is(err, ErrMissing) || err == nil && !record.owned(actor, revision) {
				if condition.missing {
					return nil
				}
				return ErrConflict
			}
			if err != nil {
				return err
			}
			if record.Submitted || condition.missing || record.NextOffset != condition.offset || !record.ExpiresAt.Equal(condition.expires) {
				return ErrConflict
			}
			if _, err := checkWorkspaceWriter(ctx, tx, actor, connector, record.manifest.Workspace); err != nil {
				return err
			}
		}
		deletion, err := tx.ExecContext(ctx, `DELETE FROM cmp_local_workspace_uploads
			WHERE `+workspaceUploadKey+` AND (requester,requester_revision)=($5,$6) AND NOT submitted`,
			scope.Tenant, scope.Project, connector, id, actor.Principal, revision)
		if err != nil {
			return err
		}
		count, err := deletion.RowsAffected()
		if err != nil {
			return err
		}
		if count == 0 {
			if condition != nil {
				return ErrConflict
			}
			return nil
		}
		return recordChange(ctx, tx, actor, id, "workspace_upload_discarded")
	})
}

func checkWorkspaceUploadReady(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, op Operation) error {
	record, err := readWorkspaceUpload(ctx, tx, scope, connector, op.ID)
	if errors.Is(err, ErrMissing) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	requester := scope
	requester.Principal = op.Requester
	member, err := identity.NewStore(tx).AuthorizeProject(ctx, requester, identity.Execute)
	if err != nil {
		return err
	}
	key, err := currentWorkspaceUploadKey(ctx, tx, scope, connector, record.manifest)
	if err != nil {
		return err
	}
	expected, err := record.manifest.operation()
	if err != nil {
		return err
	}
	if !record.Submitted || record.NextOffset != record.manifest.Size || expected != op.OperationInput ||
		key != record.siteKey || !record.owned(requester, member.Revision) {
		return ErrConflict
	}
	return nil
}

func (s Store) fetchWorkspaceUpload(ctx context.Context, token string, scope identity.Scope, connector, id string,
	input workspaceUploadFetch,
) (workspaceUploadPayload, error) {
	var result workspaceUploadPayload
	if len(input.Lease) != 26 || !workspaceJobID.MatchString(id) || !validSHA(input.SHA256) {
		return result, ErrInvalid
	}
	err := s.withAgent(ctx, token, scope, connector, func(tx *sql.Tx, _ identity.Scope) error {
		op, err := authorizeActiveOperation(ctx, tx, scope, connector, id, input.operationLeaseInput, false)
		if err != nil {
			return err
		}
		if op.Plan.Kind != workspaceUploadKind {
			return ErrConflict
		}
		record, err := readWorkspaceUpload(ctx, tx, scope, connector, id)
		if err != nil {
			return err
		}
		result.Manifest = record.manifest
		if input.Offset == -1 {
			return nil
		}
		if record.manifest.partSize(input.Offset) == 0 {
			return ErrInvalid
		}
		var raw []byte
		err = tx.QueryRowContext(ctx, `SELECT sealed FROM cmp_local_workspace_upload_parts WHERE `+workspaceUploadKey+
			` AND byte_offset=$5`, scope.Tenant, scope.Project, connector, id, input.Offset).Scan(&raw)
		if err != nil {
			return err
		}
		result.Part = &WorkspaceUploadPart{Offset: input.Offset}
		return json.Unmarshal(raw, &result.Part.Sealed)
	})
	return result, err
}

func PruneWorkspaceUploads(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM cmp_local_workspace_upload_parts p USING cmp_local_operations o
		WHERE (p.tenant_id,p.project_id)=($1,$2) AND
		(o.tenant_id,o.project_id,o.connector_id,o.operation_id)=(p.tenant_id,p.project_id,p.connector_id,p.upload_id)
		AND o.status IN ('succeeded','rejected','uncertain','cancelled')`, tenant, project); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM cmp_local_workspace_uploads
		WHERE (tenant_id,project_id)=($1,$2) AND expires_at<=statement_timestamp()`, tenant, project)
	return err
}
