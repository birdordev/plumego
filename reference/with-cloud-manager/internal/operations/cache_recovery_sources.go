package operations

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

type CacheRecoverySourceQuery struct {
	Account, Region, SourceID, Cursor string
	Limit                             int
}

type CacheRecoverySource struct {
	OperationID string    `json:"backup_operation_id"`
	CompletedAt time.Time `json:"completed_at"`
	NotAfter    time.Time `json:"not_after"`
	FileCount   int       `json:"file_count"`
}

type CacheRecoverySources struct {
	Items []CacheRecoverySource `json:"items"`
	Next  string                `json:"next,omitempty"`
}

func (s Store) ListCacheRecoverySources(ctx context.Context, token string, scope identity.Scope, q CacheRecoverySourceQuery) (CacheRecoverySources, error) {
	if q.Limit < 1 || q.Limit > 100 || len(q.Cursor) > 1024 || !operationKey.MatchString(q.Account) || !operationKey.MatchString(q.Region) ||
		!provider.ValidCacheBackupSource(provider.AlibabaECS, q.SourceID) {
		return CacheRecoverySources{}, ErrInvalidQuery
	}
	page := CacheRecoverySources{Items: make([]CacheRecoverySource, 0, q.Limit+1)}
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		actor, err := operationActor(ctx, tx, token, scope, identity.Execute)
		if err != nil {
			return err
		}
		target, err := inventory.ResolveMutationPreview(ctx, tx, actor, q.Account, q.Region, q.SourceID, provider.CacheInstance)
		if err != nil {
			return err
		}
		_, product, err := inventory.CacheMutationTarget(ctx, tx, target, q.SourceID)
		if errors.Is(err, identity.ErrAccountStale) || (err == nil && (target.Provider != provider.AlibabaECS || product != provider.AlibabaTair)) {
			return identity.ErrForbidden
		}
		if err != nil {
			return err
		}
		var owned bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM cmp_cloud_accounts WHERE (tenant_id,project_id,account_id)=($1,$2,$3))`,
			actor.Tenant, actor.Project, q.Account).Scan(&owned); err != nil {
			return err
		}
		if !owned {
			return identity.ErrForbidden
		}
		filters := []string{"cache-recovery-sources", actor.Tenant, actor.Project, q.Account, q.Region, q.SourceID,
			strconv.FormatInt(target.CredentialRevision, 10), strconv.FormatInt(target.OwnershipRevision, 10)}
		position, err := readOperationPosition(filters, q.Cursor, false)
		if err != nil {
			return err
		}
		return listClassicCacheRecoverySources(ctx, tx, actor, target, q, position, &page)
	})
	if err != nil {
		return CacheRecoverySources{}, err
	}
	return page, nil
}

func listClassicCacheRecoverySources(ctx context.Context, tx *sql.Tx, actor identity.Scope, target inventory.MutationTarget,
	q CacheRecoverySourceQuery, position operationPosition, page *CacheRecoverySources) (retErr error) {
	args := append(classicCacheBackupArgs(actor, target, q.SourceID), q.Limit+1)
	query := `SELECT o.operation_id,o.updated_at,` + classicCacheBackupDeadline + `,cardinality(b.backup_file_ids)` +
		classicCacheBackupEvidence + ` AND o.updated_at>statement_timestamp()-make_interval(secs=>$9::double precision)` +
		` AND ` + classicCacheBackupDeadline + `>statement_timestamp()`
	if position.ID != "" {
		query += ` AND (o.updated_at,o.operation_id)<($11,$12)`
		args = append(args, position.Time, position.ID)
	}
	rows, err := tx.QueryContext(ctx, query+` ORDER BY o.updated_at DESC,o.operation_id DESC LIMIT $10`, args...)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	for rows.Next() {
		var source CacheRecoverySource
		if err := rows.Scan(&source.OperationID, &source.CompletedAt, &source.NotAfter, &source.FileCount); err != nil {
			return err
		}
		page.Items = append(page.Items, source)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(page.Items) > q.Limit {
		page.Items = page.Items[:q.Limit]
		last := page.Items[q.Limit-1]
		page.Next, err = encodeOperationPosition(operationPosition{Filter: position.Filter, Time: last.CompletedAt.UTC(), ID: last.OperationID})
	}
	return err
}
