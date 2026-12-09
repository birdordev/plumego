package localruntime

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/identity"
)

func (s Store) AuthorizeOperation(ctx context.Context, token string, scope identity.Scope, id, key, fingerprint string) (Operation, error) {
	if !validSHA(fingerprint) {
		return Operation{}, ErrInvalid
	}
	var result Operation
	err := s.withAgent(ctx, token, scope, id, func(tx *sql.Tx, _ identity.Scope) error {
		op, err := readOperation(ctx, tx, scope, id, key)
		if err != nil {
			return err
		}
		if op.Status != operationClaimed || op.Plan.SHA256 != fingerprint || op.ClaimUntil == nil ||
			op.ApprovedUntil == nil || op.Approver == "" || op.Requester == op.Approver {
			return ErrConflict
		}
		var authorized bool
		err = tx.QueryRowContext(ctx, `SELECT cmp_operation_recovery_allows($1,true)
			AND clock_timestamp() < $2 AND clock_timestamp() < $3`, op.CreatedAt, op.ClaimUntil, op.ApprovedUntil).Scan(&authorized)
		if err != nil {
			return err
		}
		if !authorized {
			return ErrConflict
		}
		identityStore := identity.NewStore(tx)
		approval := scope
		approval.Principal = op.Approver
		if _, err := identityStore.AuthorizeProject(ctx, approval, identity.Approve); err != nil {
			return err
		}
		requester := scope
		requester.Principal = op.Requester
		if _, err := identityStore.AuthorizeProject(ctx, requester, identity.Execute); err != nil {
			return err
		}
		result = op
		return nil
	})
	return result, err
}
