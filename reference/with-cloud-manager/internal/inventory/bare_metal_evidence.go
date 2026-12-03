package inventory

import (
	"context"
	"database/sql"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgstandby"
	"with-cloud-manager/internal/provider"
)

type BareMetalEvidenceTarget struct {
	Asset                 MutationTarget
	Binding               identity.CloudAccountBinding
	actor                 identity.Scope
	account, site, system string
}

func (s Store) ReadBareMetalEvidenceTarget(ctx context.Context, project identity.Scope, token, account, site, system string) (BareMetalEvidenceTarget, error) {
	var target BareMetalEvidenceTarget
	err := pgstandby.WithPrimaryRead(ctx, s.db, func(tx *sql.Tx) error {
		var err error
		target, err = readBareMetalEvidenceTarget(ctx, tx, project, token, account, site, system)
		return err
	})
	if err != nil {
		return BareMetalEvidenceTarget{}, err
	}
	return target, nil
}

func readBareMetalEvidenceTarget(ctx context.Context, tx *sql.Tx, project identity.Scope, token, account, site, system string) (BareMetalEvidenceTarget, error) {
	auth := identity.NewStore(tx)
	actor, err := auth.AuthenticateRequest(ctx, token)
	if err != nil {
		return BareMetalEvidenceTarget{}, err
	}
	if actor.Tenant != project.Tenant {
		return BareMetalEvidenceTarget{}, identity.ErrForbidden
	}
	actor.Project = project.Project
	membership, err := auth.AuthorizeProject(ctx, actor, identity.Manage)
	if err != nil {
		return BareMetalEvidenceTarget{}, err
	}
	asset, err := ReadBareMetalTarget(ctx, tx, actor, account, site, system)
	if err != nil {
		return BareMetalEvidenceTarget{}, err
	}
	if asset.MembershipRevision != membership.Revision || asset.Provider != provider.Redfish || asset.RemoteIdentity == "" {
		return BareMetalEvidenceTarget{}, identity.ErrAccountStale
	}
	binding, err := auth.CloudAccountBinding(ctx, actor.Tenant, account)
	if err != nil {
		return BareMetalEvidenceTarget{}, err
	}
	if binding.Revision != asset.CredentialRevision || binding.Provider != asset.Provider || binding.RemoteIdentity != asset.RemoteIdentity {
		return BareMetalEvidenceTarget{}, identity.ErrAccountStale
	}
	return BareMetalEvidenceTarget{Asset: asset, Binding: binding, actor: actor, account: account, site: site, system: system}, nil
}

const bareMetalEvidenceQueryTimeout = 3 * time.Second

// ReserveBareMetalEvidenceRead 为一次采证请求申请站点共享额度并复核原始授权。
func (s Store) ReserveBareMetalEvidenceRead(parent context.Context, target BareMetalEvidenceTarget, token string, identityCheck bool) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(parent, bareMetalEvidenceQueryTimeout)
	defer cancel()
	apiClass := "control-read"
	if identityCheck {
		apiClass = "identity"
	}
	var waitMillis int64
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		if err := pgstandby.RequirePrimary(ctx, tx); err != nil {
			return err
		}
		var active bool
		err := tx.QueryRowContext(ctx, `SELECT lease_valid,coalesce(ceil(extract(epoch FROM retry_at-checked_at)*1000)::bigint,0)
			FROM cmp_reserve_cloud_read('redfish',$1,$2,$3,$4,$5,
				statement_timestamp()+$6*interval '1 millisecond',NULL)`,
			target.actor.Tenant, target.account, target.Binding.RemoteIdentity, target.site, apiClass,
			bareMetalEvidenceQueryTimeout.Milliseconds()).Scan(&active, &waitMillis)
		if err != nil {
			return err
		}
		if !active {
			return context.DeadlineExceeded
		}
		// 等待读取额度的行锁期间授权可能变化。预留后以新的语句快照确认，失败时回滚额度。
		current, err := readBareMetalEvidenceTarget(ctx, tx, target.actor, token, target.account, target.site, target.system)
		if err != nil {
			return err
		}
		if current != target {
			return identity.ErrAccountStale
		}
		return nil
	})
	return time.Duration(waitMillis) * time.Millisecond, err
}
