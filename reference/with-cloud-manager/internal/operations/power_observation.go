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

const PowerObservationMigration = "0155_power_observation_authority"

const powerObservationRestarted = "power_observation_restarted"

func reviewedInstanceObservation(op Operation) bool {
	if op.Status != "observing" || op.ResourceKind != provider.Instance {
		return false
	}
	if op.Action == "delete" {
		return op.OutcomeReason == observationQueueRestarted || op.OutcomeReason == deletionObservationRestarted
	}
	if volumeAction(op.Action) {
		return op.OutcomeReason == observationQueueRestarted || op.OutcomeReason == volumeObservationRestarted
	}
	return instancePowerAction(op.Action) &&
		(op.OutcomeReason == observationQueueRestarted || op.OutcomeReason == powerObservationRestarted)
}

func supportsInstanceObservation(op Operation, providerName string) bool {
	if op.ResourceKind != provider.Instance {
		return false
	}
	if op.Action == "delete" {
		return providerName == "aws-ec2" || providerName == provider.AlibabaECS || (requestIDPattern.MatchString(op.ProviderRequestID) &&
			(providerName == provider.HuaweiECS || providerName == "openstack"))
	}
	if volumeAction(op.Action) {
		return supportsVolumeAction(providerName)
	}
	if !instancePowerAction(op.Action) {
		return false
	}
	if op.Action != "reboot" {
		return true
	}
	return requestIDPattern.MatchString(op.ProviderRequestID) &&
		(providerName == provider.TencentCVM || providerName == provider.HuaweiECS || providerName == "openstack")
}

func instanceDispatchRecorded(ctx context.Context, tx *sql.Tx, id string) (bool, error) {
	var dispatched bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM cmp_instance_operation_events
		WHERE operation_id=$1 AND status='applying')`, id).Scan(&dispatched)
	return dispatched, err
}

func canRetryInstanceObservation(ctx context.Context, tx *sql.Tx, actor identity.Scope, op Operation) (bool, error) {
	if !requiresInstanceObservationAuthority(op) || (op.Status != "needs_review" && op.QueueIssueReason == "") {
		return false, nil
	}
	var providerName string
	err := tx.QueryRowContext(ctx, `SELECT provider FROM cmp_cloud_accounts WHERE (tenant_id,account_id)=($1,$2)`,
		actor.Tenant, op.Account).Scan(&providerName)
	if err != nil || !supportsInstanceObservation(op, providerName) {
		return false, err
	}
	if op.Action == "delete" && preservesDeletionDisks(providerName) && !op.RequiresDeletionDiskObservation {
		return false, nil
	}
	return instanceDispatchRecorded(ctx, tx, op.ID)
}

func requiresInstanceObservationAuthority(op Operation) bool {
	return instancePowerAction(op.Action) || op.Action == "delete" || volumeAction(op.Action)
}

func authorizeInstanceObservation(ctx context.Context, tx *sql.Tx, actor identity.Scope, op Operation, ownership, credential, volumeRevision int64) (identity.AccountAccess, error) {
	var target inventory.MutationTarget
	var err error
	if op.Action == "delete" {
		target, err = authorizeInstanceDeletionReview(ctx, tx, actor, op)
	} else {
		target, err = inventory.ResolveOwnedInstanceObservation(ctx, tx, actor, op.Account, op.Region, op.AssetID)
	}
	if err != nil {
		return identity.AccountAccess{}, err
	}
	if !supportsInstanceObservation(op, target.Provider) {
		return identity.AccountAccess{}, ErrConflict
	}
	if err := checkInstanceObservationOwnership(ctx, tx, actor, op.Account, target, ownership, credential); err != nil {
		return identity.AccountAccess{}, err
	}
	if op.Action == "delete" {
		if preservesDeletionDisks(target.Provider) {
			exists, err := hasDeletionPreservation(ctx, tx, op.ID)
			if err != nil {
				return identity.AccountAccess{}, err
			}
			if !exists {
				return identity.AccountAccess{}, ErrConflict
			}
		}
		return target.AccountAccess, nil
	}
	if volumeAction(op.Action) {
		volume, err := inventory.ResolveOwnedVolumeObservation(ctx, tx, actor, op.Account, op.Region, op.VolumeID)
		if err != nil {
			return identity.AccountAccess{}, err
		}
		if err := checkInstanceObservationOwnership(ctx, tx, actor, op.Account, volume, volumeRevision, credential); err != nil {
			return identity.AccountAccess{}, err
		}
		return target.AccountAccess, checkObservationReviewer(ctx, tx, actor, target.MembershipRevision)
	}
	if _, err := lockInstanceObservationMember(ctx, tx, actor); err != nil {
		return identity.AccountAccess{}, err
	}
	return authorizeLaunchObservation(ctx, tx, actor, op.Account)
}

func checkObservationReviewer(ctx context.Context, tx *sql.Tx, actor identity.Scope, expected int64) error {
	revision, err := lockInstanceObservationMember(ctx, tx, actor)
	if err != nil {
		return err
	}
	if revision != expected {
		return identity.ErrAccountStale
	}
	_, err = identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Approve)
	return err
}

func lockInstanceObservationMember(ctx context.Context, tx *sql.Tx, actor identity.Scope) (int64, error) {
	var revision int64
	err := tx.QueryRowContext(ctx, `SELECT m.revision FROM cmp_memberships AS m JOIN cmp_principals AS p USING (tenant_id,principal_id)
		WHERE (m.tenant_id,m.project_id,m.principal_id)=($1,$2,$3) AND m.active AND p.active FOR SHARE OF m,p`,
		actor.Tenant, actor.Project, actor.Principal).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, identity.ErrForbidden
	}
	return revision, err
}

func checkInstanceObservationOwnership(ctx context.Context, tx *sql.Tx, actor identity.Scope, account string,
	target inventory.MutationTarget, ownership, credential int64) error {
	delta := target.CredentialRevision - credential
	revision := target.OwnershipRevision
	if target.OwnershipSource != "manual" {
		// Inherited or tag-assigned revisions include the account generation; only write-mode changes with audit evidence are excluded.
		revision -= delta
	}
	if revision != ownership || delta < 0 {
		return identity.ErrAccountStale
	}
	if delta == 0 {
		return nil
	}
	var modeChangesOnly bool
	err := tx.QueryRowContext(ctx, `SELECT count(*)=$5 AND COALESCE(bool_and(e.action IN ('disable-write','enable-write') AND e.project_id=a.project_id),false)
		FROM cmp_cloud_account_events AS e JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
		WHERE (tenant_id,account_id)=($1,$2) AND e.revision>$3 AND e.revision<=$4`,
		actor.Tenant, account, credential, target.CredentialRevision, delta).Scan(&modeChangesOnly)
	if err == nil && !modeChangesOnly {
		return identity.ErrAccountStale
	}
	return err
}

func bindInstanceObservation(ctx context.Context, tx *sql.Tx, id, reviewer, evidence string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_power_observation_authority (operation_id,reviewer_id,evidence_ref)
		VALUES ($1,$2,$3) ON CONFLICT (operation_id) DO UPDATE SET (reviewer_id,evidence_ref)=(EXCLUDED.reviewer_id,EXCLUDED.evidence_ref)`,
		id, reviewer, evidence)
	return err
}

func checkInstanceObservation(ctx context.Context, tx *sql.Tx, w *work) error {
	actor := w.actor
	var membership, credential int64
	err := tx.QueryRowContext(ctx, `SELECT a.reviewer_id,r.membership_revision,r.credential_revision
		FROM cmp_power_observation_authority AS a JOIN cmp_instance_observation_retries AS r USING (operation_id,reviewer_id,evidence_ref)
		WHERE a.operation_id=$1 AND r.tenant_id=$2`, w.ID, actor.Tenant).Scan(&actor.Principal, &membership, &credential)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrForbidden
	}
	if err != nil {
		return err
	}
	access, err := authorizeInstanceObservation(ctx, tx, actor, w.Operation, w.ownership, w.credential, w.volumeRevision)
	if err == nil && (access.MembershipRevision != membership || access.CredentialRevision != credential) {
		return identity.ErrAccountStale
	}
	return err
}

func (s Store) settleRebootObservation(ctx context.Context, task mq.Task, w work, status, reason string) error {
	result := workerResult{status: status, reason: reason, requestID: w.ProviderRequestID}
	err := s.recordWorkerResult(ctx, task, result, func(ctx context.Context, tx *sql.Tx) error {
		if err := checkOperationTarget(ctx, tx, &w); err != nil {
			return err
		}
		if !reviewedInstanceObservation(w.Operation) {
			revision, err := lockInstanceObservationMember(ctx, tx, w.actor)
			if err != nil {
				return err
			}
			if revision != w.membership {
				return identity.ErrAccountStale
			}
		}
		return writeTransition(ctx, tx, task.ID, w.Status, status, reason, "")
	})
	if errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) || errors.Is(err, ErrConflict) {
		return s.endUnavailable(ctx, task, w)
	}
	return err
}
