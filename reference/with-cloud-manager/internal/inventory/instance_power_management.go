package inventory

import (
	"context"
	"database/sql"
	"errors"
	"math"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

const InstancePowerManagementMigration = "0242_instance_power_management"

type PowerManagement struct {
	Mode              string `json:"mode"`
	Revision          int64  `json:"revision,string"`
	OwnershipRevision int64  `json:"ownership_revision,string"`
}

type PowerManagementInput struct {
	Mode              string `json:"mode"`
	OwnershipRevision int64  `json:"ownership_revision,string"`
}

func (s Store) InstancePowerManagement(ctx context.Context, token string, scope identity.Scope, target InstancePowerTarget) (PowerManagement, error) {
	if !target.valid() {
		return PowerManagement{}, identity.ErrAccountInvalid
	}
	var result PowerManagement
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		actor, err := authorizePowerSpec(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		binding, err := powerManagementTarget(ctx, tx, actor, target, false)
		if err != nil {
			return err
		}
		result, err = ReadPowerManagement(ctx, tx, binding.ScopeID, target.ID)
		result.OwnershipRevision = binding.OwnershipRevision
		return err
	})
	return result, err
}

func (s Store) SetInstancePowerManagement(ctx context.Context, token string, scope identity.Scope, target InstancePowerTarget,
	expected int64, input PowerManagementInput) (PowerManagement, error) {
	if !target.valid() || expected < 0 || input.OwnershipRevision < 1 ||
		(input.Mode != "observe" && input.Mode != "platform" && input.Mode != "external") {
		return PowerManagement{}, identity.ErrAccountInvalid
	}
	var result PowerManagement
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		binding, err := powerManagementTarget(ctx, tx, actor, target, true)
		if err != nil {
			return err
		}
		result, err = ReadPowerManagement(ctx, tx, binding.ScopeID, target.ID)
		if err != nil {
			return err
		}
		result.OwnershipRevision = binding.OwnershipRevision
		if result.Revision != expected || result.OwnershipRevision != input.OwnershipRevision {
			return identity.ErrAccountStale
		}
		if result.Mode == input.Mode {
			return nil
		}
		return writePowerManagement(ctx, tx, actor, target, binding.ScopeID, input.Mode, &result)
	})
	return result, err
}

func powerManagementTarget(ctx context.Context, tx *sql.Tx, actor identity.Scope, target InstancePowerTarget, lock bool) (MutationTarget, error) {
	binding, err := resolveMutation(ctx, tx, actor, target.Account, target.Region, target.ID, provider.Instance, true, identity.View, lock)
	if err != nil {
		return binding, err
	}
	if provider.InstanceStoppedState(binding.Provider) == "" {
		return MutationTarget{}, identity.ErrAccountInvalid
	}
	return binding, nil
}

func ReadPowerManagement(ctx context.Context, tx *sql.Tx, scopeID int64, id string) (PowerManagement, error) {
	var result PowerManagement
	err := tx.QueryRowContext(ctx, `SELECT mode,revision FROM cmp_instance_power_management
		WHERE (scope_id,external_id)=($1,$2)`, scopeID, id).Scan(&result.Mode, &result.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return PowerManagement{Mode: "account"}, nil
	}
	return result, err
}

func (m PowerManagement) AllowsPowerWrite() bool {
	return m.Mode == "account" || m.Mode == "platform"
}

func writePowerManagement(ctx context.Context, tx *sql.Tx, actor identity.Scope, target InstancePowerTarget, scopeID int64,
	mode string, result *PowerManagement) error {
	// 调用方已持有操作受理和派发共用的资产行锁。
	var active bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cmp_instance_operations
		WHERE (scope_id,external_id)=($1,$2) AND action IN ('start','stop','reboot')
		  AND status IN ('awaiting_approval','queued','applying','observing','needs_review'))`, scopeID, target.ID).Scan(&active)
	if err != nil {
		return err
	}
	if active || result.Revision == math.MaxInt64 {
		return identity.ErrAccountConflict
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO cmp_instance_power_management AS current (scope_id,external_id,mode)
		VALUES ($1,$2,$3) ON CONFLICT (scope_id,external_id) DO UPDATE
		SET mode=EXCLUDED.mode,revision=current.revision+1 RETURNING mode,revision`,
		scopeID, target.ID, mode).Scan(&result.Mode, &result.Revision)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,region,actor_id,outcome,revision,occurred_at)
		VALUES ($1,$2,'ownership','set-instance-power-management',$3,'instance',$4,$5,$6,$7,$8,statement_timestamp())`,
		actor.Tenant, actor.Project, target.ID, target.Account, target.Region, actor.Principal, result.Mode, result.Revision)
	return err
}
