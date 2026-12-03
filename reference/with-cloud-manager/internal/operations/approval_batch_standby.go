package operations

import (
	"context"
	"encoding/json"
	"errors"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgstandby"
)

var errApprovalBatchNotReplicated = errors.New("operation approval batch is not visible on the durable standby")

func (s AdmissionStandby) verifyBatchApproval(ctx context.Context, reviewer identity.Scope, key string, hash []byte, receipt BatchApprovalReceipt) error {
	if !s.Enabled() {
		return nil
	}
	encoded, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	var replicated bool
	err = s.db.QueryRowContext(ctx, `SELECT `+pgstandby.DurableRead+` AND EXISTS (
		SELECT 1 FROM cmp_operation_approval_batches
		WHERE (tenant_id,project_id,reviewer_id,idempotency_key)=($1,$2,$3,$4)
		  AND request_hash=$5 AND receipt=$6::jsonb
	)`, reviewer.Tenant, reviewer.Project, reviewer.Principal, key, hash, string(encoded)).Scan(&replicated)
	if err != nil || !replicated {
		return errors.Join(errApprovalBatchNotReplicated, err)
	}
	return nil
}
