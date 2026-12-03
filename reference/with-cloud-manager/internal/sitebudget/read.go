package sitebudget

import (
	"context"
	"database/sql"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/pgstandby"
	"with-cloud-manager/internal/provider"
)

type Scope struct {
	Provider, Tenant, Account, Region, RemoteIdentity string
}

// ReadGuard 为每个现场请求预留共享额度，并在额度锁可用后复核本次采证授权。
func ReadGuard(db *sql.DB, scope Scope, authorize func(context.Context, *sql.Tx) error) func(context.Context, bool) error {
	return func(ctx context.Context, identityCheck bool) error {
		apiClass := "control-read"
		if identityCheck {
			apiClass = "identity"
		}
		for {
			wait, err := reserveRead(ctx, db, scope, apiClass, authorize)
			if err != nil {
				return err
			}
			if wait == 0 {
				return ctx.Err()
			}
			deadline, bounded := ctx.Deadline()
			if !bounded || time.Until(deadline) <= wait {
				return &provider.Failure{Kind: provider.Throttled, RetryAfter: wait}
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
	}
}

func reserveRead(parent context.Context, db *sql.DB, scope Scope, apiClass string, authorize func(context.Context, *sql.Tx) error) (time.Duration, error) {
	const queryTimeout = 3 * time.Second
	ctx, cancel := context.WithTimeout(parent, queryTimeout)
	defer cancel()
	var waitMillis int64
	err := dbutil.WithTransaction(ctx, db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		if err := pgstandby.RequirePrimary(ctx, tx); err != nil {
			return err
		}
		var active bool
		err := tx.QueryRowContext(ctx, `SELECT lease_valid,coalesce(ceil(extract(epoch FROM retry_at-checked_at)*1000)::bigint,0)
			FROM cmp_reserve_cloud_read($1,$2,$3,$4,$5,$6,statement_timestamp()+$7*interval '1 millisecond',NULL)`,
			scope.Provider, scope.Tenant, scope.Account, scope.RemoteIdentity, scope.Region, apiClass, queryTimeout.Milliseconds()).
			Scan(&active, &waitMillis)
		if err != nil {
			return err
		}
		if !active {
			return context.DeadlineExceeded
		}
		// 在等待额度行锁后读取新的授权快照。复核失败会回滚额度预留。
		return authorize(ctx, tx)
	})
	return time.Duration(waitMillis) * time.Millisecond, err
}
