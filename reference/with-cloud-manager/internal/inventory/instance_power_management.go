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
const InstanceManagementCoverageMigration = "0243_instance_management_coverage"

const powerManagementCoverage = "power"
const lifecycleManagementCoverage = "lifecycle"

type PowerManagement struct {
	Mode              string `json:"mode"`
	Coverage          string `json:"coverage"`
	Revision          int64  `json:"revision,string"`
	OwnershipRevision int64  `json:"ownership_revision,string"`
}

type PowerManagementInput struct {
	Mode              string `json:"mode"`
	Coverage          string `json:"coverage,omitempty"`
	OwnershipRevision int64  `json:"ownership_revision,string"`
}

func (s Store) InstancePowerManagement(ctx context.Context, token string, scope identity.Scope, target InstancePowerTarget) (PowerManagement, error) {
	if !target.valid() {
		return PowerManagement{}, identity.ErrAccountInvalid
	}
	var result PowerManagement
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		actor, err := authorizeAssetView(ctx, tx, token, scope)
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
		(input.Coverage != "" && input.Coverage != powerManagementCoverage && input.Coverage != lifecycleManagementCoverage) ||
		!validManagementMode(input.Mode) {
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
		if input.Coverage == "" {
			input.Coverage = result.Coverage
		}
		if result.Mode == input.Mode && result.Coverage == input.Coverage {
			return nil
		}
		if result.requiresTakeover(input) {
			return ErrManagementTakeoverRequired
		}
		return writePowerManagement(ctx, tx, actor, target, binding.ScopeID, input, "", &result)
	})
	return result, err
}

func powerManagementTarget(ctx context.Context, tx *sql.Tx, actor identity.Scope, target InstancePowerTarget, lock bool) (MutationTarget, error) {
	binding, err := resolveMutation(ctx, tx, actor, target.Account, target.Region, target.ID, provider.Instance, true, identity.View, lock)
	if err != nil {
		return binding, err
	}
	if !SupportsAssetManagement(binding.Provider) {
		return MutationTarget{}, identity.ErrAccountInvalid
	}
	return binding, nil
}

func SupportsAssetManagement(vendor string) bool {
	switch vendor {
	case provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS:
		return true
	default:
		return false
	}
}

func ReadPowerManagement(ctx context.Context, tx *sql.Tx, scopeID int64, id string) (PowerManagement, error) {
	var result PowerManagement
	err := tx.QueryRowContext(ctx, `SELECT mode,coverage,revision FROM cmp_instance_power_management
		WHERE (scope_id,external_id)=($1,$2)`, scopeID, id).Scan(&result.Mode, &result.Coverage, &result.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return PowerManagement{Mode: "account", Coverage: powerManagementCoverage}, nil
	}
	return result, err
}

func (m PowerManagement) AllowsInstanceWrite(changesPower bool) bool {
	return m.Mode == "account" || m.Mode == "platform" || (m.Coverage == powerManagementCoverage && !changesPower)
}

func (m PowerManagement) requiresTakeover(input PowerManagementInput) bool {
	next := PowerManagement{Mode: input.Mode, Coverage: input.Coverage}
	if m.Coverage == "" {
		return !(ManagementMode{Mode: m.Mode}).AllowsWrite() && (ManagementMode{Mode: next.Mode}).AllowsWrite()
	}
	return (!m.AllowsInstanceWrite(true) && next.AllowsInstanceWrite(true)) ||
		(!m.AllowsInstanceWrite(false) && next.AllowsInstanceWrite(false))
}

func writePowerManagement(ctx context.Context, tx *sql.Tx, actor identity.Scope, target InstancePowerTarget, scopeID int64,
	input PowerManagementInput, takeoverID string, result *PowerManagement) error {
	// 调用方已持有操作受理和派发共用的资产行锁。
	var active bool
	lifecycle := result.Coverage == lifecycleManagementCoverage || input.Coverage == lifecycleManagementCoverage
	requested := PowerManagement{Mode: input.Mode, Coverage: input.Coverage}
	restrictConsole := result.AllowsInstanceWrite(false) && !requested.AllowsInstanceWrite(false)
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cmp_instance_operations AS op
			LEFT JOIN cmp_instance_resize_intents AS resize USING (operation_id)
			WHERE (op.scope_id,op.external_id)=($1,$2)
			AND op.status IN ('awaiting_approval','queued','applying','observing','needs_review')
			AND (op.action IN ('start','stop','reboot')
			    OR ($3 AND op.action IN ('delete','retire-instance','resize-instance','attach-volume','detach-volume'))
			    OR (op.action='resize-instance' AND resize.accept_auto_start)))
		OR ($3 AND EXISTS (SELECT 1 FROM cmp_network_intents AS intent
			JOIN cmp_instance_operations AS op USING (operation_id)
			WHERE (intent.parent_scope_id,intent.parent_id)=($1,$2) AND (intent.binding_address IS NOT NULL OR op.action='create-image')
			AND op.status IN ('awaiting_approval','queued','applying','observing','needs_review')))
		OR ($4 AND EXISTS (SELECT 1 FROM cmp_instance_console_grants
			WHERE (scope_id,asset_id)=($1,$2) AND expires_at>statement_timestamp()
			AND (status IN ('awaiting_approval','approved','in_use') OR (status='revoked' AND relay_open))))`,
		scopeID, target.ID, lifecycle, restrictConsole).Scan(&active)
	if err != nil {
		return err
	}
	if active || result.Revision == math.MaxInt64 {
		return identity.ErrAccountConflict
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO cmp_instance_power_management AS current (scope_id,external_id,mode,coverage,takeover_request_id)
		VALUES ($1,$2,$3,$4,NULLIF($5,'')) ON CONFLICT (scope_id,external_id) DO UPDATE
		SET mode=EXCLUDED.mode,coverage=EXCLUDED.coverage,revision=current.revision+1,takeover_request_id=EXCLUDED.takeover_request_id
		RETURNING mode,coverage,revision`, scopeID, target.ID, input.Mode, input.Coverage, takeoverID).
		Scan(&result.Mode, &result.Coverage, &result.Revision)
	if err != nil {
		return err
	}
	action := "set-instance-power-management"
	if result.Coverage == lifecycleManagementCoverage {
		action = "set-instance-lifecycle-management"
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,region,actor_id,outcome,revision,occurred_at)
		VALUES ($1,$2,'ownership',$3,$4,'instance',$5,$6,$7,$8,$9,statement_timestamp())`,
		actor.Tenant, actor.Project, action, target.ID, target.Account, target.Region, actor.Principal, result.Mode, result.Revision)
	return err
}
