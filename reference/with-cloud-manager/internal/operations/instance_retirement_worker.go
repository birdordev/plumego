package operations

import (
	"context"
	"database/sql"
	"errors"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const RetirementEvidenceMigration = "0205_instance_retirement_evidence"
const TencentRetirementEvidenceMigration = "0207_tencent_retirement_disk_evidence"

const tencentRetirementObservationTopic = "cmp.instance.tencent-retirement-observation.v1"

func canObserveRetirement(op Operation, providerName string) bool {
	return providerName == provider.TencentCVM || requestIDPattern.MatchString(op.ProviderRequestID)
}

func checkInstanceRetirement(ctx context.Context, tx *sql.Tx, w *work) error {
	var diskRevision int64
	var observer creationObserver
	w.retirement.InstanceID = w.AssetID
	err := tx.QueryRowContext(ctx, `SELECT o.scope_id,r.disk_scope,i.system_disk_id,i.disk_ownership_revision,
		i.observation_reviewer,i.observation_membership_revision,i.observation_credential_revision
		FROM cmp_instance_retirement_intents AS i JOIN cmp_instance_operations AS o USING(operation_id)
		JOIN cmp_instance_retirement_reservations AS r USING(operation_id)
		WHERE o.operation_id=$1 AND (r.tenant_id,r.project_id,r.instance_scope,r.instance_id,r.disk_id)=
		(o.tenant_id,o.project_id,o.scope_id,o.external_id,i.system_disk_id)`, w.ID).
		Scan(&w.retirementScope, &w.retirementDiskScope, &w.retirement.SystemDiskID, &diskRevision,
			&observer.principal, &observer.membership, &observer.credential)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrAccountStale
	}
	if err != nil {
		return err
	}
	target, beforeWrite, err := resolveApprovedAssetChange(ctx, tx, w, w.retirementScope, observer, provider.Instance)
	if err != nil {
		return err
	}
	if !w.retirement.ValidFor(target.Provider) {
		return identity.ErrAccountStale
	}
	if !beforeWrite {
		if target.Provider == provider.TencentCVM && w.ProviderRequestID == "" {
			dispatched, err := instanceDispatchRecorded(ctx, tx, w.ID)
			if err != nil {
				return err
			}
			if !dispatched {
				return ErrConflict
			}
		}
		return checkRetirementReadbackTarget(ctx, tx, w, target, observer, diskRevision)
	}
	id, err := retirementDiskID(ctx, tx, target, w.AssetID)
	if err != nil {
		return err
	}
	if id != w.retirement.SystemDiskID {
		return identity.ErrAccountStale
	}
	disk, err := resolveRetirementDisk(ctx, tx, w.actor, w.Account, w.Region, id)
	if err == nil && (disk.ScopeID != w.retirementDiskScope || disk.OwnershipRevision != diskRevision) {
		return identity.ErrAccountStale
	}
	return err
}

func checkRetirementReadbackTarget(ctx context.Context, tx *sql.Tx, w *work, instance inventory.MutationTarget,
	observer creationObserver, diskRevision int64) error {
	actor := w.actor
	if observer.principal != "" {
		actor.Principal = observer.principal
	}
	disk, err := inventory.ResolveVolumeRemovalObservation(ctx, tx, actor, w.Account, w.Region, w.retirement.SystemDiskID)
	if err != nil {
		return err
	}
	if disk.ScopeID != w.retirementDiskScope ||
		disk.CredentialRevision != instance.CredentialRevision || disk.MembershipRevision != instance.MembershipRevision {
		return identity.ErrAccountStale
	}
	if observer.principal != "" {
		if err := checkInstanceObservationOwnership(ctx, tx, actor, w.Account, disk, diskRevision, w.credential); err != nil {
			return err
		}
		return checkObservationReviewer(ctx, tx, actor, instance.MembershipRevision)
	}
	if disk.OwnershipRevision != diskRevision {
		return identity.ErrAccountStale
	}
	revision, err := lockInstanceObservationMember(ctx, tx, actor)
	if err == nil && revision != instance.MembershipRevision {
		return identity.ErrAccountStale
	}
	return err
}

func (s Store) processInstanceRetirement(ctx context.Context, task mq.Task, w work, client provider.InstanceOperator, scope provider.Scope) (bool, error) {
	if w.Status == "applying" {
		if err := s.transition(ctx, task, "applying", "observing", "submission_outcome_unknown", ""); err != nil {
			return false, err
		}
		w.Status = "observing"
	}
	retirer, ok := client.(provider.InstanceRetirer)
	if !ok {
		return false, s.endUnavailable(ctx, task, w)
	}
	if w.Status == "queued" {
		send, err := retirer.PrepareInstanceRetirement(ctx, scope, w.retirement)
		return s.dispatchSingleMutation(ctx, task, w, send, err, "instance_retirement")
	}
	if !canObserveRetirement(w.Operation, scope.Provider) {
		return false, s.transition(ctx, task, w.Status, "needs_review", "instance_retirement_receipt_required", "")
	}
	result, err := retirer.ObserveInstanceRetirement(ctx, scope, w.retirement, w.ProviderRequestID)
	review := result == provider.ActionFailed || task.Attempts >= task.MaxAttempts ||
		provider.IsFailure(err, provider.Unauthorized) || provider.IsFailure(err, provider.Unsupported) || provider.IsFailure(err, provider.InvalidResponse)
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), accountingTimeout)
	defer cancel()
	return s.recordInstanceRetirementObservation(cleanup, task, w, err == nil && result == provider.ActionSucceeded, review)
}

func (s Store) recordInstanceRetirementObservation(ctx context.Context, task mq.Task, w work, absent, review bool) (bool, error) {
	const successReason = "instance_retirement_observed"
	const reviewReason = "instance_retirement_requires_evidence"
	finished := false
	result := workerResult{status: "succeeded", reason: successReason}
	if review {
		result.fallbackStatus, result.fallbackReason = "needs_review", reviewReason
	}
	err := s.recordWorkerResult(ctx, task, result, func(ctx context.Context, tx *sql.Tx) error {
		if err := inventory.LockVolumeScopes(ctx, tx, w.actor, w.Account, w.Region); err != nil {
			return err
		}
		if err := checkInstanceRetirement(ctx, tx, &w); err != nil {
			return err
		}
		var count int
		scopedStatus := w.binding.Provider == provider.AlibabaECS || w.binding.Provider == provider.TencentCVM
		if err := tx.QueryRowContext(ctx, `UPDATE cmp_instance_retirement_intents SET
			absence_observations=CASE WHEN NOT $2::bool THEN 0
				WHEN $4::bool AND (last_scoped_status_attempt=0 OR last_scoped_status_attempt<>last_absence_attempt) THEN 1
				WHEN last_absence_attempt=$3 THEN absence_observations
				WHEN last_absence_attempt=$3-1 THEN LEAST(absence_observations+1,2)
				ELSE 1 END,
			last_absence_attempt=CASE WHEN $2::bool THEN $3 ELSE 0 END,
			last_scoped_status_attempt=CASE WHEN $2::bool AND $4::bool THEN $3 ELSE 0 END
			WHERE operation_id=$1 RETURNING absence_observations`, w.ID, absent, task.Attempts, scopedStatus).Scan(&count); err != nil {
			return err
		}
		if count == 2 {
			finished = true
			if err := recordConfirmedInstanceDeletion(ctx, tx, w.retirementScope, w.AssetID); err != nil {
				return err
			}
			if w.binding.Provider == provider.HuaweiECS || w.binding.Provider == provider.TencentCVM {
				if err := inventory.MarkVolumeReleased(ctx, tx, w.retirementDiskScope, w.retirement.SystemDiskID); err != nil {
					return err
				}
			}
			return writeTransition(ctx, tx, w.ID, w.Status, "succeeded", successReason, "")
		}
		if review {
			finished = true
			return writeTransition(ctx, tx, w.ID, w.Status, "needs_review", reviewReason, "")
		}
		return nil
	})
	if errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) || errors.Is(err, ErrConflict) {
		return false, s.endUnavailable(ctx, task, w)
	}
	return !finished, err
}
