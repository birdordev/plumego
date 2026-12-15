package localruntime

import (
	"context"
	"database/sql"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
)

func (s Store) submitWorkspaceBatch(ctx context.Context, token string, scope identity.Scope, connector string,
	plans []OperationInput,
) (OperationPage, error) {
	result := OperationPage{Items: make([]Operation, 0, len(plans))}
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := lockWorkspaceWriter(ctx, tx, token, scope, connector, plans[0].Plan.Target)
		if err != nil {
			return err
		}
		replay, err := readCommittedWorkspaceBatch(ctx, tx, actor, connector, plans)
		if err != nil {
			return err
		}
		if replay != nil {
			result.Items = replay
			return nil
		}
		if err := checkWorkspaceBatchReady(ctx, tx, scope, connector, plans); err != nil {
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

func readCommittedWorkspaceBatch(ctx context.Context, tx *sql.Tx, actor identity.Scope, connector string,
	plans []OperationInput,
) (_ []Operation, retErr error) {
	ids := make([]string, len(plans))
	for i, input := range plans {
		ids[i] = input.ID
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+operationFields+` FROM cmp_local_operations`+operationScope+
		` AND operation_id=ANY($4::text[]) ORDER BY array_position($4::text[],operation_id)`,
		actor.Tenant, actor.Project, connector, ids)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	items := make([]Operation, 0, len(plans))
	for rows.Next() {
		op, err := scanOperation(rows)
		if err != nil {
			return nil, err
		}
		if op.Requester != actor.Principal {
			return nil, ErrConflict
		}
		items = append(items, op)
	}
	if err := rows.Err(); err != nil || len(items) != len(plans) {
		return nil, err
	}
	for i, op := range items {
		if op.OperationInput != plans[i] {
			return nil, ErrConflict
		}
	}
	return items, nil
}
