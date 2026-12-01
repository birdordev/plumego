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

const InstanceDesiredPowerMigration = "0192_instance_desired_power"

type InstancePowerTarget struct{ Account, Region, ID string }

type DesiredPowerInput struct {
	State             string `json:"state"`
	MaxAgeSeconds     int    `json:"max_age_seconds"`
	OwnershipRevision int64  `json:"ownership_revision,string"`
}

func (s Store) DesiredInstancePower(ctx context.Context, token string, scope identity.Scope, target InstancePowerTarget) (InstancePowerReport, error) {
	if !target.valid() {
		return InstancePowerReport{}, identity.ErrAccountInvalid
	}
	var report InstancePowerReport
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		actor, err := authorizeAssetView(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		report, err = ReadInstancePowerReport(ctx, tx, actor, target)
		return err
	})
	return report, err
}

func (s Store) SetDesiredInstancePower(ctx context.Context, token string, scope identity.Scope, target InstancePowerTarget,
	expected int64, input DesiredPowerInput) (InstancePowerReport, error) {
	if !target.valid() || !input.valid() || expected < 0 {
		return InstancePowerReport{}, identity.ErrAccountInvalid
	}
	var report InstancePowerReport
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		if err := lockInstancePower(ctx, tx, actor, target); err != nil {
			return err
		}
		item, err := readInstancePower(ctx, tx, actor, target)
		if err != nil {
			return err
		}
		if err := updateInstancePowerSpec(ctx, tx, actor, target, &item, input, expected); err != nil {
			return err
		}
		report = item.report()
		return nil
	})
	return report, err
}

func (target InstancePowerTarget) valid() bool {
	return validRegionalAsset(target.Account, target.Region, target.ID)
}

func validRegionalAsset(account, region, id string) bool {
	return account != "" && len(account) <= 256 && region != "" && len(region) <= 256 &&
		id != "" && len(id) <= provider.MaxObjectIDSize &&
		validInventoryText(account) && validInventoryText(region) && validInventoryText(id)
}

func (input DesiredPowerInput) valid() bool {
	return (input.State == "unset" || input.State == "running" || input.State == "stopped") &&
		input.MaxAgeSeconds >= 60 && input.MaxAgeSeconds <= 604800 && input.OwnershipRevision > 0
}

func authorizeAssetView(ctx context.Context, tx *sql.Tx, token string, scope identity.Scope) (identity.Scope, error) {
	actor, _, err := authorizeAssetViewer(ctx, tx, token, scope)
	return actor, err
}

func authorizeAssetViewer(ctx context.Context, tx *sql.Tx, token string, scope identity.Scope) (identity.Scope, identity.Membership, error) {
	auth := identity.NewStore(tx)
	actor, err := auth.AuthenticateRequest(ctx, token)
	if err != nil {
		return identity.Scope{}, identity.Membership{}, err
	}
	if actor.Tenant != scope.Tenant {
		return identity.Scope{}, identity.Membership{}, identity.ErrForbidden
	}
	actor.Project = scope.Project
	member, err := auth.AuthorizeProject(ctx, actor, identity.View)
	return actor, member, err
}

func lockInstancePower(ctx context.Context, tx *sql.Tx, actor identity.Scope, target InstancePowerTarget) error {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT s.scope_id FROM cmp_inventory_scopes AS s
		JOIN cmp_inventory_objects AS o USING (scope_id)
		JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
		WHERE (s.tenant_id,s.account_id,s.region,s.kind,o.external_id)=($1,$2,$3,'instance',$4)
		FOR SHARE OF a FOR UPDATE OF o`, actor.Tenant, target.Account, target.Region, target.ID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrForbidden
	}
	return err
}

func updateInstancePowerSpec(ctx context.Context, tx *sql.Tx, actor identity.Scope, target InstancePowerTarget,
	item *instancePowerRecord, input DesiredPowerInput, expected int64) error {
	if item.spec.Revision != expected || item.ownershipRevision != input.OwnershipRevision {
		return identity.ErrAccountStale
	}
	if input.State == "unset" && item.spec.Revision == 0 {
		return nil
	}
	if item.spec.State == input.State && item.spec.MaxAgeSeconds == input.MaxAgeSeconds && item.hasCurrentSpec() {
		return nil
	}
	if (input.State != "unset" && (item.observation.Removed || item.observation.Missing || !item.accessible)) || expected == math.MaxInt64 {
		return identity.ErrAccountConflict
	}
	err := tx.QueryRowContext(ctx, `INSERT INTO cmp_instance_desired_power
		(tenant_id,project_id,scope_id,external_id,state,max_age_seconds,ownership_revision,ownership_source)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (tenant_id,project_id,scope_id,external_id) DO UPDATE SET
			state=EXCLUDED.state,max_age_seconds=EXCLUDED.max_age_seconds,revision=cmp_instance_desired_power.revision+1,
			ownership_revision=EXCLUDED.ownership_revision,ownership_source=EXCLUDED.ownership_source,modified_at=statement_timestamp()
		RETURNING revision,modified_at`, actor.Tenant, actor.Project, item.scopeID, target.ID,
		input.State, input.MaxAgeSeconds, input.OwnershipRevision, item.ownershipSource).Scan(&item.spec.Revision, &item.spec.ModifiedAt)
	if err != nil {
		return err
	}
	item.spec.State = input.State
	item.spec.MaxAgeSeconds = input.MaxAgeSeconds
	item.boundRevision = item.ownershipRevision
	item.boundSource = item.ownershipSource
	_, err = tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,region,actor_id,outcome,revision,occurred_at)
		VALUES ($1,$2,'ownership','set-instance-desired-power',$3,'instance',$4,$5,$6,$7,$8,statement_timestamp())`,
		actor.Tenant, actor.Project, target.ID, target.Account, target.Region, actor.Principal, input.State, item.spec.Revision)
	return err
}
