package operations

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"with-cloud-manager/internal/identity"
)

type BareMetalChangeHandoff struct {
	ReclaimID      string                    `json:"reclaim_id"`
	RemoteIdentity string                    `json:"remote_identity"`
	RequestedAt    time.Time                 `json:"requested_at"`
	Recovery       *BareMetalHandoffRecovery `json:"recovery,omitempty"`
}

type BareMetalHandoffRecovery struct {
	ID                 string `json:"id"`
	CredentialRevision int64  `json:"credential_revision,string"`
	OwnershipRevision  int64  `json:"ownership_revision,string"`
}

func readBareMetalHandoff(ctx context.Context, tx *sql.Tx, actor identity.Scope, operation string) (*BareMetalChangeHandoff, error) {
	var handoff BareMetalChangeHandoff
	var recovered BareMetalHandoffRecovery
	var account string
	err := tx.QueryRowContext(ctx, `SELECT r.reclaim_id, a.remote_identity, r.requested_at, o.account_id,
		COALESCE(recovery.recovery_id,''),r.credential_revision,r.ownership_revision
		FROM cmp_instance_operations AS o JOIN cmp_bare_metal_reclaims AS r
		  ON (r.tenant_id,r.project_id,r.scope_id,r.account_id,r.site_id,r.system_id)=
		     (o.tenant_id,o.project_id,o.scope_id,o.account_id,o.region,o.external_id)
		JOIN cmp_asset_ownership_events AS e
		  ON (e.tenant_id,e.scope_id,e.external_id,e.revision,e.from_project)=
		     (r.tenant_id,r.scope_id,r.system_id,r.consumed_ownership_revision,r.project_id)
		JOIN cmp_cloud_accounts AS a ON (a.tenant_id,a.account_id,a.credential_revision)=(r.tenant_id,r.account_id,r.credential_revision)
		LEFT JOIN cmp_bare_metal_reclaim_recoveries AS recovery
		  ON (recovery.tenant_id,recovery.project_id,recovery.reclaim_id,recovery.credential_revision,recovery.evidence_sha256)=
		     (r.tenant_id,r.project_id,r.reclaim_id,r.credential_revision,r.evidence_sha256)
		  AND recovery.state='verified' AND recovery.reviewed_at BETWEEN r.verified_at AND e.created_at
		  AND (r.credential_revision>o.credential_revision OR
		       (r.credential_revision,r.ownership_revision)=(o.credential_revision,o.ownership_revision))
		  AND (r.requested_credential_revision,COALESCE(r.requested_ownership_revision,r.ownership_revision))=
		      (o.credential_revision,o.ownership_revision)
		WHERE (o.tenant_id,o.project_id,o.operation_id)=($1,$2,$3)
		  AND o.resource_kind='bare-metal' AND o.status='succeeded' AND o.updated_at<=r.requested_at
		  AND r.state='consumed' AND e.created_at BETWEEN r.verified_at AND r.consumed_at AND e.to_project<>r.project_id
		  AND ((r.credential_revision,r.ownership_revision)=(o.credential_revision,o.ownership_revision) OR recovery.recovery_id IS NOT NULL)
		  AND a.provider='redfish' AND a.mode IN ('read_only','write_enabled') AND a.remote_identity<>''
		ORDER BY r.consumed_at DESC,r.reclaim_id DESC LIMIT 1`, actor.Tenant, actor.Project, operation).
		Scan(&handoff.ReclaimID, &handoff.RemoteIdentity, &handoff.RequestedAt, &account,
			&recovered.ID, &recovered.CredentialRevision, &recovered.OwnershipRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if recovered.ID != "" {
		handoff.Recovery = &recovered
	}
	if _, err := identity.NewStore(tx).AuthorizeAccount(ctx, actor, account, identity.View); err != nil {
		if errors.Is(err, identity.ErrForbidden) {
			return nil, nil
		}
		return nil, err
	}
	return &handoff, nil
}
