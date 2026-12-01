package inventory

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

const TakeoverConstraintMigration = "0249_management_takeover_constraint"

func (s Store) ReviewManagementTakeover(ctx context.Context, token string, scope identity.Scope, target AssetManagementTarget,
	input ManagementTakeoverReview) (ManagementTakeover, error) {
	if !validTakeoverID(input.ID) || (input.Decision != "approve" && input.Decision != "reject") {
		return ManagementTakeover{}, identity.ErrAccountInvalid
	}
	var result ManagementTakeover
	err := s.withManagementTakeover(ctx, token, scope, target, identity.Approve, func(tx *sql.Tx, actor identity.Scope, binding MutationTarget, current PowerManagement) error {
		request, err := scanManagementTakeover(tx.QueryRowContext(ctx, `SELECT `+takeoverProjection+` FROM cmp_asset_management_takeovers
			WHERE (request_id,tenant_id,project_id,scope_id,external_id)=($1,$2,$3,$4,$5)`,
			input.ID, actor.Tenant, actor.Project, binding.ScopeID, target.ID))
		if errors.Is(err, sql.ErrNoRows) || (err == nil && request.requester == actor.Principal) {
			return identity.ErrForbidden
		}
		if err != nil {
			return err
		}
		final := "rejected"
		if input.Decision == "approve" {
			final = "approved"
		}
		if request.Status != "pending" {
			if request.Status != final || request.reviewer != actor.Principal {
				return identity.ErrAccountConflict
			}
			result = request
			return nil
		}
		if !request.live {
			return identity.ErrAccountConflict
		}
		if request.modeRevision != current.Revision || request.ownership != binding.OwnershipRevision || request.credential != binding.CredentialRevision {
			return identity.ErrAccountStale
		}
		result, err = scanManagementTakeover(tx.QueryRowContext(ctx, `UPDATE cmp_asset_management_takeovers
			SET status=$2,reviewer_id=$3,reviewed_at=statement_timestamp()
			WHERE request_id=$1 AND status='pending' AND expires_at>statement_timestamp() RETURNING `+takeoverProjection,
			request.ID, final, actor.Principal))
		if errors.Is(err, sql.ErrNoRows) {
			return identity.ErrAccountConflict
		}
		if err != nil {
			return err
		}
		if input.Decision == "approve" {
			if err := applyManagementTakeover(ctx, tx, actor, target, binding, current, request); err != nil {
				return err
			}
		}
		return auditManagementTakeover(ctx, tx, actor, target, result, "review-management-takeover")
	})
	return result, err
}

func applyManagementTakeover(ctx context.Context, tx *sql.Tx, actor identity.Scope, target AssetManagementTarget,
	binding MutationTarget, current PowerManagement, request ManagementTakeover) error {
	applicant := actor
	applicant.Principal = request.requester
	member, err := identity.NewStore(tx).AuthorizeProject(ctx, applicant, identity.Manage)
	if err != nil {
		return err
	}
	if member.Revision != request.memberVersion {
		return identity.ErrAccountStale
	}
	input := PowerManagementInput{Mode: request.Mode, Coverage: request.Coverage, OwnershipRevision: request.ownership}
	if !current.requiresTakeover(input) {
		return identity.ErrAccountStale
	}
	if target.Kind == provider.Instance {
		instance := InstancePowerTarget{Account: target.Account, Region: target.Region, ID: target.ID}
		return writePowerManagement(ctx, tx, actor, instance, binding.ScopeID, input, request.ID, &current)
	}
	asset := ManagementMode{Mode: current.Mode, Revision: current.Revision, OwnershipRevision: current.OwnershipRevision}
	return writeAssetManagement(ctx, tx, actor, target, binding.ScopeID, input.Mode, request.ID, &asset)
}
