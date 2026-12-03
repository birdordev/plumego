package operations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgstandby"
)

var errAdmissionNotReplicated = errors.New("operation admission is not visible on the durable standby")

type AdmissionStandby struct{ db *sql.DB }

func NewAdmissionStandby(db *sql.DB) AdmissionStandby { return AdmissionStandby{db: db} }

func (s AdmissionStandby) Enabled() bool { return s.db != nil }

func (s AdmissionStandby) Ready(ctx context.Context) bool {
	if s.db == nil {
		return true
	}
	var ready bool
	err := s.db.QueryRowContext(ctx, `SELECT `+pgstandby.DurableRead+`
		AND has_table_privilege('cmp_instance_operations','SELECT')
		AND has_table_privilege('cmp_operation_batches','SELECT')
		AND has_table_privilege('cmp_operation_batch_items','SELECT')
		AND has_table_privilege('cmp_operation_approval_batches','SELECT')`).Scan(&ready)
	return err == nil && ready
}

func (s AdmissionStandby) Verify(ctx context.Context, scope identity.Scope, batchID string, operations []Operation) error {
	if s.db == nil {
		return nil
	}
	if len(operations) == 0 || len(operations) > MaxBatchItems || (batchID == "" && len(operations) != 1) {
		return errAdmissionNotReplicated
	}
	type receipt struct {
		Position int       `json:"position"`
		ID       string    `json:"id"`
		Account  string    `json:"account"`
		Region   string    `json:"region"`
		Kind     string    `json:"kind"`
		Action   string    `json:"action"`
		AssetID  string    `json:"asset_id"`
		VolumeID string    `json:"volume_id"`
		Accepted time.Time `json:"accepted"`
	}
	expected := make([]receipt, len(operations))
	for i := range operations {
		op := &operations[i]
		expected[i] = receipt{
			Position: i, ID: op.ID, Account: op.Account, Region: op.Region,
			Kind: string(op.ResourceKind), Action: op.Action, AssetID: op.AssetID,
			VolumeID: op.VolumeID, Accepted: op.CreatedAt,
		}
	}
	raw, err := json.Marshal(expected)
	if err != nil {
		return err
	}
	var replicated bool
	// 创建操作的回执可能尚无资产 ID，备库此时可能已重放最终的 ID。
	err = s.db.QueryRowContext(ctx, `SELECT `+pgstandby.DurableRead+` AND (
		SELECT count(*) FROM jsonb_to_recordset($4::jsonb)
			AS expected(position integer,id text,account text,region text,kind text,action text,asset_id text,volume_id text,accepted timestamptz)
		JOIN cmp_instance_operations AS op ON op.operation_id=expected.id
		WHERE (op.tenant_id,op.project_id)=($1,$2)
		  AND (op.account_id,op.region,op.resource_kind,op.action,op.created_at)=
		      (expected.account,expected.region,expected.kind,expected.action,expected.accepted)
		  AND (expected.asset_id='' OR op.external_id=expected.asset_id)
		  AND COALESCE(op.volume_id,'')=expected.volume_id
		  AND ($3='' OR EXISTS (
			SELECT 1 FROM cmp_operation_batches AS batch JOIN cmp_operation_batch_items AS item
			  ON (item.tenant_id,item.project_id,item.principal_id,item.batch_key)=
			     (batch.tenant_id,batch.project_id,batch.principal_id,batch.idempotency_key)
			WHERE (batch.tenant_id,batch.project_id,batch.batch_id,batch.item_count)=($1,$2,$3,$5)
			  AND item.principal_id=op.principal_id AND item.operation_key=op.idempotency_key
			  AND item.position=expected.position
		  ))
	)=$5`, scope.Tenant, scope.Project, batchID, raw, len(operations)).Scan(&replicated)
	if err != nil || !replicated {
		return errors.Join(errAdmissionNotReplicated, err)
	}
	return nil
}
