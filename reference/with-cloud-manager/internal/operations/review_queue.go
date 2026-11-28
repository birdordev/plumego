package operations

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"with-cloud-manager/internal/identity"
)

func listPendingReviews(ctx context.Context, tx *sql.Tx, actor identity.Scope, q Query, p operationPosition, page *OperationPage) error {
	if p.ID == "" || p.Timed {
		if err := appendPendingReviews(ctx, tx, actor, q, p, page, true); err != nil || page.Next != "" {
			return err
		}
	}
	return appendPendingReviews(ctx, tx, actor, q, p, page, false)
}

func appendPendingReviews(ctx context.Context, tx *sql.Tx, actor identity.Scope, q Query, p operationPosition,
	page *OperationPage, timed bool) (retErr error) {
	var statement strings.Builder
	args := []any{actor.Tenant, actor.Project, actor.Principal}
	param := func(value any) string {
		args = append(args, value)
		return "$" + strconv.Itoa(len(args))
	}
	statement.WriteString("SELECT " + operationFields)
	order := "o.created_at,o.operation_id"
	if timed {
		order = "d.expires_at,d.operation_id"
		statement.WriteString(`,d.expires_at FROM cmp_operation_approval_deadlines AS d
			JOIN cmp_instance_operations AS o USING (operation_id)
			WHERE (d.tenant_id,d.project_id)=($1,$2) AND d.pending AND d.expires_at>transaction_timestamp()`)
	} else {
		statement.WriteString(`,NULL::timestamptz FROM cmp_instance_operations AS o
			WHERE NOT EXISTS (SELECT 1 FROM cmp_operation_approval_deadlines AS d WHERE d.operation_id=o.operation_id)`)
	}
	statement.WriteString(" AND (o.tenant_id,o.project_id)=($1,$2) AND o.status='awaiting_approval' AND o.principal_id<>$3")
	writeOperationFilters(&statement, q, param)
	if p.ID != "" && p.Timed == timed {
		statement.WriteString(" AND (" + order + ")>(" + param(p.Time) + "," + param(p.ID) + ")")
	}
	statement.WriteString(" ORDER BY " + order + " LIMIT " + param(q.Limit-len(page.Items)+1))
	rows, err := tx.QueryContext(ctx, statement.String(), args...)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	for rows.Next() {
		if len(page.Items) == q.Limit {
			if err := page.setNext(p.Filter); err != nil {
				return err
			}
			break
		}
		var op Operation
		if err := scanOperation(rows, &op, &op.ApprovalExpiresAt); err != nil {
			return err
		}
		page.Items = append(page.Items, op)
	}
	return rows.Err()
}
