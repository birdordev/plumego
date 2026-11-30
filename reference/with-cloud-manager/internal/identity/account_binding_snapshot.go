package identity

import (
	"context"
	"database/sql"

	dbutil "github.com/birdordev/plumego/store/db"
)

// ReadCloudAccountBindings 读取同一已授权项目快照中的有效云账号绑定。
func (a AccountAdmin) ReadCloudAccountBindings(ctx context.Context, token string, scope Scope, accounts []string) (map[string]CloudAccountBinding, error) {
	if len(accounts) == 0 || len(accounts) > 64 {
		return nil, ErrAccountInvalid
	}
	bindings := make(map[string]CloudAccountBinding, len(accounts))
	err := dbutil.WithTransaction(ctx, a.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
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
			bindings[account] = binding
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return bindings, nil
}
