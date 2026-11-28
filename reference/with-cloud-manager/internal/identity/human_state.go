package identity

import (
	"context"
	"database/sql"
	"errors"
	"math"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbschema"
)

const HumanIdentityStateMigration = "0187_human_identity_state"

var (
	ErrHumanIdentityMissing = errors.New("human identity not found")
	ErrHumanIdentityStale   = errors.New("human identity revision changed")
)

type HumanIdentityState struct {
	Tenant    string `json:"tenant"`
	Principal string `json:"principal"`
	Active    bool   `json:"active"`
	Revision  int64  `json:"revision,string"`
}

func MigrateHumanIdentityState(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, HumanIdentityStateMigration)
}

const humanIdentityStateQuery = `SELECT active,human_state_revision FROM cmp_principals
	WHERE (tenant_id,principal_id)=($1,$2) AND kind='human'`

func readHumanIdentityState(row *sql.Row, tenant, principal string) (HumanIdentityState, error) {
	state := HumanIdentityState{Tenant: tenant, Principal: principal}
	err := row.Scan(&state.Active, &state.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return HumanIdentityState{}, ErrHumanIdentityMissing
	}
	return state, err
}

func (s IdentityInstaller) HumanState(ctx context.Context, tenant, principal string) (HumanIdentityState, error) {
	if !accountIdentifier.MatchString(tenant) || !accountIdentifier.MatchString(principal) {
		return HumanIdentityState{}, ErrIdentityInstallInvalid
	}
	return readHumanIdentityState(s.db.QueryRowContext(ctx, humanIdentityStateQuery, tenant, principal), tenant, principal)
}

func (s IdentityInstaller) SetHumanState(ctx context.Context, tenant, principal string, expected int64, active bool) (HumanIdentityState, error) {
	if !accountIdentifier.MatchString(tenant) || !accountIdentifier.MatchString(principal) || expected < 1 {
		return HumanIdentityState{}, ErrIdentityInstallInvalid
	}
	var state HumanIdentityState
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		if err := lockInstallTenant(ctx, tx, tenant); err != nil {
			return err
		}
		var err error
		state, err = readHumanIdentityState(tx.QueryRowContext(ctx, humanIdentityStateQuery+" FOR UPDATE", tenant, principal), tenant, principal)
		if err != nil {
			return err
		}
		if state.Revision != expected {
			return ErrHumanIdentityStale
		}
		if state.Active == active {
			return nil
		}
		if state.Revision == math.MaxInt64 {
			return ErrIdentityInstallConflict
		}
		if !active {
			if err := retainAffectedProjectAdmins(ctx, tx, tenant, principal); err != nil {
				return err
			}
		}
		state, err = updateHumanIdentityState(ctx, tx, state, active)
		return err
	})
	if err != nil {
		return HumanIdentityState{}, err
	}
	return state, nil
}

func retainAffectedProjectAdmins(ctx context.Context, tx *sql.Tx, tenant, principal string) error {
	var stranded bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM cmp_memberships AS affected
		WHERE (affected.tenant_id,affected.principal_id)=($1,$2)
			AND affected.active AND affected.role='admin'
			AND NOT EXISTS (SELECT 1`+activeMembership+`
				WHERE (m.tenant_id,m.project_id)=(affected.tenant_id,affected.project_id)
					AND m.principal_id<>$2 AND `+projectAdminUsable+"))", tenant, principal).Scan(&stranded)
	if err == nil && stranded {
		return ErrLastProjectAdmin
	}
	return err
}

func updateHumanIdentityState(ctx context.Context, tx *sql.Tx, state HumanIdentityState, active bool) (HumanIdentityState, error) {
	const query = `UPDATE cmp_principals SET active=$3,human_state_revision=human_state_revision+1
		WHERE (tenant_id,principal_id)=($1,$2) RETURNING active,human_state_revision`
	next, err := readHumanIdentityState(tx.QueryRowContext(ctx, query, state.Tenant, state.Principal, active), state.Tenant, state.Principal)
	if err != nil {
		return HumanIdentityState{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM cmp_browser_sessions WHERE (tenant_id,principal_id)=($1,$2)`,
		state.Tenant, state.Principal); err != nil {
		return HumanIdentityState{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE cmp_memberships SET revision=revision+1
		WHERE (tenant_id,principal_id)=($1,$2) AND active`, state.Tenant, state.Principal); err != nil {
		return HumanIdentityState{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_identity_install_records
		(tenant_id,action,subject_id,principal_id,state_revision,active) VALUES ($1,'set-human-state',$2,$2,$3,$4)`,
		state.Tenant, state.Principal, next.Revision, next.Active); err != nil {
		return HumanIdentityState{}, err
	}
	outcome := "disabled"
	if next.Active {
		outcome = "enabled"
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,outcome,revision,occurred_at)
		SELECT tenant_id,project_id,'project_access','set-human-state',principal_id,'human-identity','',$3,$4,clock_timestamp()
		FROM cmp_memberships WHERE (tenant_id,principal_id)=($1,$2)`,
		state.Tenant, state.Principal, outcome, next.Revision)
	return next, err
}
