package operations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

const DeletionPreservationMigration = "0206_instance_deletion_preservation"
const HuaweiDeletionPreservationMigration = "0210_huawei_deletion_preservation"

const alibabaDeletionObservationTopic = "cmp.instance.alibaba-deletion-observation.v1"
const huaweiDeletionObservationTopic = "cmp.instance.huawei-deletion-observation.v1"

func preservesDeletionDisks(providerName string) bool {
	return providerName == provider.AlibabaECS || providerName == provider.HuaweiECS
}

func storeDeletionPreservation(ctx context.Context, tx *sql.Tx, w work, plan provider.PreservedDeletionDisks) error {
	disks, err := json.Marshal(plan.IDs)
	if err != nil {
		return err
	}
	if len(plan.IDs) > 0 {
		if err := checkPreservedDiskManagement(ctx, tx, w, string(disks)); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cmp_instance_deletion_preservation(operation_id,zone,disk_ids)
		VALUES ($1,$2,$3::jsonb)`, w.ID, plan.Zone, string(disks))
	return err
}

func checkPreservedDiskManagement(ctx context.Context, tx *sql.Tx, w work, disks string) error {
	const targets = `(s.tenant_id,s.account_id,s.region,s.kind)=($1,$2,$3,'volume')
		AND o.external_id IN (SELECT jsonb_array_elements_text($4::jsonb))`
	var locked int
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM (
		SELECT o.external_id FROM cmp_inventory_scopes AS s JOIN cmp_inventory_objects AS o USING (scope_id)
		WHERE `+targets+` ORDER BY o.external_id COLLATE "C" FOR UPDATE OF o) AS disks`,
		w.actor.Tenant, w.Account, w.Region, disks).Scan(&locked)
	if err != nil || locked == 0 {
		return err
	}
	// 取得云盘行锁后重新读取策略，包含等待锁期间提交的管理模式变更。
	var protected bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM cmp_inventory_scopes AS s JOIN cmp_inventory_objects AS o USING (scope_id)
		JOIN cmp_asset_management_modes AS m ON (m.scope_id,m.external_id)=(o.scope_id,o.external_id)
		WHERE `+targets+` AND m.mode IN ('observe','external'))`,
		w.actor.Tenant, w.Account, w.Region, disks).Scan(&protected)
	if err == nil && protected {
		return ErrConflict
	}
	return err
}

func hasDeletionPreservation(ctx context.Context, tx *sql.Tx, id string) (bool, error) {
	var present bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM cmp_instance_deletion_preservation WHERE operation_id=$1)`, id).Scan(&present)
	return present, err
}

func (s Store) observePreservingDeletion(ctx context.Context, task mq.Task, w work, scope provider.Scope, adapter provider.InstanceOperator) (bool, error) {
	observer, ok := adapter.(provider.InstanceDeletionPreserver)
	if !ok {
		return false, s.endUnavailable(ctx, task, w)
	}
	var plan provider.PreservedDeletionDisks
	var diskIDs []byte
	err := s.db.QueryRowContext(ctx, `SELECT zone,disk_ids FROM cmp_instance_deletion_preservation WHERE operation_id=$1`, w.ID).Scan(&plan.Zone, &diskIDs)
	if errors.Is(err, sql.ErrNoRows) {
		return false, s.transition(ctx, task, w.Status, "needs_review", "deletion_completion_requires_evidence", "")
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(diskIDs, &plan.IDs); err != nil {
		return false, err
	}
	result, err := observer.ObservePreservingDeletion(ctx, scope, w.AssetID, w.ProviderRequestID, plan)
	complete := err == nil && result == provider.ActionSucceeded
	var state, reason string
	switch {
	case err == nil && result == provider.ActionFailed:
		state, reason = "failed", "provider_deletion_failed"
	case task.Attempts >= task.MaxAttempts || provider.IsFailure(err, provider.InvalidResponse) ||
		provider.IsFailure(err, provider.Unauthorized) || provider.IsFailure(err, provider.Unsupported):
		state, reason = "needs_review", "deletion_completion_requires_evidence"
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), accountingTimeout)
	defer cancel()
	return s.recordDeletionPreservation(cleanup, task, w, complete, state, reason)
}

func (s Store) recordDeletionPreservation(ctx context.Context, task mq.Task, w work, complete bool, state, reason string) (bool, error) {
	const successReason = "provider_deletion_confirmed"
	done := false
	result := workerResult{status: "succeeded", reason: successReason, fallbackStatus: state, fallbackReason: reason}
	err := s.recordWorkerResult(ctx, task, result, func(ctx context.Context, tx *sql.Tx) error {
		scopeID, err := instanceDeletionSettlementScope(ctx, tx, w)
		if err != nil {
			return err
		}
		var count int
		if err := tx.QueryRowContext(ctx, `UPDATE cmp_instance_deletion_preservation SET
			complete_rounds=CASE WHEN NOT $2::bool THEN 0
				WHEN last_complete_attempt=$3 THEN complete_rounds
				WHEN last_complete_attempt=$3-1 THEN LEAST(complete_rounds+1,2) ELSE 1 END,
			last_complete_attempt=CASE WHEN $2::bool THEN $3 ELSE 0 END
			WHERE operation_id=$1 RETURNING complete_rounds`, w.ID, complete, task.Attempts).Scan(&count); err != nil {
			return err
		}
		if count == 2 {
			done = true
			if err := recordConfirmedInstanceDeletion(ctx, tx, scopeID, w.AssetID); err != nil {
				return err
			}
			return writeTransition(ctx, tx, w.ID, w.Status, "succeeded", successReason, "")
		}
		if state != "" {
			done = true
			return writeTransition(ctx, tx, w.ID, w.Status, state, reason, "")
		}
		return nil
	})
	if errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) || errors.Is(err, ErrConflict) {
		return false, s.endUnavailable(ctx, task, w)
	}
	return !done, err
}
