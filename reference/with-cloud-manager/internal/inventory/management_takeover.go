package inventory

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

const AssetManagementTakeoverMigration = "0246_asset_management_takeover"

type ManagementTakeover struct {
	ID            string    `json:"id"`
	Mode          string    `json:"mode"`
	Coverage      string    `json:"coverage,omitempty"`
	Status        string    `json:"status"`
	ExpiresAt     time.Time `json:"expires_at"`
	modeRevision  int64
	ownership     int64
	credential    int64
	requester     string
	memberVersion int64
	reviewer      string
	live          bool
}

type ManagementTakeoverReview struct {
	ID       string `json:"id"`
	Decision string `json:"decision"`
}

const takeoverProjection = `request_id,mode,coverage,status,expires_at,mode_revision,ownership_revision,
	credential_revision,requester_id,requester_revision,COALESCE(reviewer_id,''),expires_at>statement_timestamp()`

func scanManagementTakeover(row *sql.Row) (ManagementTakeover, error) {
	var r ManagementTakeover
	err := row.Scan(&r.ID, &r.Mode, &r.Coverage, &r.Status, &r.ExpiresAt, &r.modeRevision, &r.ownership,
		&r.credential, &r.requester, &r.memberVersion, &r.reviewer, &r.live)
	return r, err
}

func (s Store) PendingManagementTakeover(ctx context.Context, token string, scope identity.Scope, target AssetManagementTarget) (*ManagementTakeover, error) {
	var result *ManagementTakeover
	err := s.withManagementTakeover(ctx, token, scope, target, identity.View, func(tx *sql.Tx, actor identity.Scope, binding MutationTarget, current PowerManagement) error {
		pending, err := pendingManagementTakeover(ctx, tx, actor, target, binding, current.Revision)
		if err == nil {
			result = &pending
		} else if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
	return result, err
}

func (s Store) RequestManagementTakeover(ctx context.Context, token string, scope identity.Scope, target AssetManagementTarget,
	expected int64, input PowerManagementInput) (ManagementTakeover, error) {
	if expected < 0 || input.OwnershipRevision < 1 || !validManagementMode(input.Mode) ||
		(input.Coverage != "" && (target.Kind != provider.Instance || (input.Coverage != powerManagementCoverage && input.Coverage != lifecycleManagementCoverage))) {
		return ManagementTakeover{}, identity.ErrAccountInvalid
	}
	var result ManagementTakeover
	err := s.withManagementTakeover(ctx, token, scope, target, identity.Manage, func(tx *sql.Tx, actor identity.Scope, binding MutationTarget, current PowerManagement) error {
		if expected != current.Revision || input.OwnershipRevision != binding.OwnershipRevision {
			return identity.ErrAccountStale
		}
		if input.Coverage == "" {
			input.Coverage = current.Coverage
		}
		if !current.requiresTakeover(input) {
			return identity.ErrAccountConflict
		}
		pending, err := pendingManagementTakeover(ctx, tx, actor, target, binding, current.Revision)
		if err == nil {
			if pending.requester != actor.Principal || pending.Mode != input.Mode || pending.Coverage != input.Coverage {
				return identity.ErrAccountConflict
			}
			result = pending
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		result, err = scanManagementTakeover(tx.QueryRowContext(ctx, `INSERT INTO cmp_asset_management_takeovers
			(request_id,tenant_id,project_id,scope_id,external_id,requester_id,requester_revision,credential_revision,
			 ownership_revision,mode_revision,mode,coverage,asset_name,account_id,region,resource_kind)
			SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,o.name,$13,$14,$15 FROM cmp_inventory_objects AS o
			WHERE (o.scope_id,o.external_id)=($4,$5) RETURNING `+takeoverProjection,
			rand.Text(), actor.Tenant, actor.Project, binding.ScopeID, target.ID, actor.Principal, binding.MembershipRevision,
			binding.CredentialRevision, binding.OwnershipRevision, current.Revision, input.Mode, input.Coverage, target.Account, target.Region, target.Kind))
		if err != nil {
			return err
		}
		return auditManagementTakeover(ctx, tx, actor, target, result, "request-management-takeover")
	})
	return result, err
}

func pendingManagementTakeover(ctx context.Context, tx *sql.Tx, actor identity.Scope, target AssetManagementTarget,
	binding MutationTarget, modeRevision int64) (ManagementTakeover, error) {
	return scanManagementTakeover(tx.QueryRowContext(ctx, `SELECT `+takeoverProjection+` FROM cmp_asset_management_takeovers AS r
		WHERE (r.tenant_id,r.project_id,r.scope_id,r.external_id)=($1,$2,$3,$4) AND r.status='pending'
		AND (r.mode_revision,r.ownership_revision,r.credential_revision)=($5,$6,$7) AND r.expires_at>statement_timestamp()
		AND `+activeTakeoverRequester+`
		ORDER BY r.created_at DESC,r.request_id DESC LIMIT 1`, actor.Tenant, actor.Project, binding.ScopeID, target.ID,
		modeRevision, binding.OwnershipRevision, binding.CredentialRevision))
}

const activeTakeoverRequester = `EXISTS (SELECT 1 FROM cmp_memberships AS m JOIN cmp_principals AS p USING(tenant_id,principal_id)
	WHERE (m.tenant_id,m.project_id,m.principal_id,m.revision)=(r.tenant_id,r.project_id,r.requester_id,r.requester_revision)
	AND m.active AND p.active AND m.role='admin')`

func (s Store) withManagementTakeover(ctx context.Context, token string, scope identity.Scope, target AssetManagementTarget, permission identity.Permission,
	fn func(*sql.Tx, identity.Scope, MutationTarget, PowerManagement) error) error {
	if (target.Kind != provider.Instance && !SupportsAssetKindManagement(target.Kind)) || !validManagementLocation(target) {
		return identity.ErrAccountInvalid
	}
	write := permission != identity.View
	var options *sql.TxOptions
	if !write {
		options = &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}
	}
	return dbutil.WithTransaction(ctx, s.db, options, func(tx *sql.Tx) error {
		var actor identity.Scope
		var err error
		if write {
			actor, err = identity.LockProjectPermission(ctx, tx, token, scope, permission)
		} else {
			actor, err = authorizeAssetView(ctx, tx, token, scope)
		}
		if err != nil {
			return err
		}
		binding, err := resolveManagementTarget(ctx, tx, actor, target, write)
		if err != nil {
			return err
		}
		var current PowerManagement
		if target.Kind == provider.Instance {
			current, err = ReadPowerManagement(ctx, tx, binding.ScopeID, target.ID)
		} else {
			var asset ManagementMode
			asset, err = ReadAssetManagement(ctx, tx, binding.ScopeID, target.ID)
			current = PowerManagement{Mode: asset.Mode, Revision: asset.Revision}
		}
		if err != nil {
			return err
		}
		current.OwnershipRevision = binding.OwnershipRevision
		return fn(tx, actor, binding, current)
	})
}

func auditManagementTakeover(ctx context.Context, tx *sql.Tx, actor identity.Scope, target AssetManagementTarget, request ManagementTakeover, action string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,region,actor_id,outcome,revision,occurred_at)
		VALUES ($1,$2,'approval',$3,$4,$5,$6,$7,$8,$9,$10,statement_timestamp())`, actor.Tenant, actor.Project, action,
		request.ID, target.Kind, target.Account, target.Region, actor.Principal, request.Status, request.modeRevision)
	return err
}
