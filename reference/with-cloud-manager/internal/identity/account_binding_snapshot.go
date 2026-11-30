package identity

import (
	"context"
	"database/sql"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/pgstandby"
)

type CloudAccountBindingSnapshot struct {
	AsOf     time.Time
	Accounts map[string]CloudAccountBinding
	Recovery dbschema.OperationRecoveryState
}

// ReadCloudAccountBindings 从主库的同一已授权项目快照读取云账号绑定及恢复状态。
func (a AccountAdmin) ReadCloudAccountBindings(ctx context.Context, token string, scope Scope, accounts []string) (CloudAccountBindingSnapshot, error) {
	if len(accounts) == 0 || len(accounts) > 64 {
		return CloudAccountBindingSnapshot{}, ErrAccountInvalid
	}
	snapshot := CloudAccountBindingSnapshot{Accounts: make(map[string]CloudAccountBinding, len(accounts))}
	err := dbutil.WithTransaction(ctx, a.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		if err := pgstandby.RequirePrimary(ctx, tx); err != nil {
			return err
		}
		store := NewStore(tx)
		actor, err := store.AuthenticateRequest(ctx, token)
		if err != nil {
			return err
		}
		if actor.Tenant != scope.Tenant {
			return ErrForbidden
		}
		actor.Project = scope.Project
		for _, account := range accounts {
			if !accountIdentifier.MatchString(account) {
				return ErrAccountInvalid
			}
			if _, err := store.AuthorizeAccount(ctx, actor, account, View); err != nil {
				return err
			}
			binding, err := store.CloudAccountBinding(ctx, scope.Tenant, account)
			if err != nil {
				return err
			}
			snapshot.Accounts[account] = binding
		}
		snapshot.Recovery, snapshot.AsOf, err = dbschema.ReadOperationRecovery(ctx, tx)
		return err
	})
	if err != nil {
		return CloudAccountBindingSnapshot{}, err
	}
	return snapshot, nil
}
