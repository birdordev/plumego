package identity

import (
	"context"
	"database/sql"
	"maps"
	"slices"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/pgstandby"
)

const CloudAccountBindingLimit = 64

type CloudAccountBindingSnapshot struct {
	AsOf     time.Time
	Accounts map[string]CloudAccountBinding
	Recovery dbschema.OperationRecoveryState
}

type CloudAccountBindingEvidence struct {
	Account            string `json:"account"`
	Owned              bool   `json:"owned"`
	Provider           string `json:"provider"`
	Mode               string `json:"mode"`
	CredentialRevision int64  `json:"credential_revision,string"`
	BindingFingerprint string `json:"binding_fingerprint"`
}

type ProjectAccountBindingEvidence struct {
	Tenant   string                           `json:"tenant"`
	Project  string                           `json:"project"`
	AsOf     time.Time                        `json:"as_of"`
	Recovery *dbschema.OperationRecoveryState `json:"recovery"`
	Accounts []CloudAccountBindingEvidence    `json:"accounts"`
}

// ReadAccountBindingEvidence 返回同一主库快照中的账号指纹，供发布核验读取。
func (a AccountAdmin) ReadAccountBindingEvidence(ctx context.Context, token string, scope Scope, accounts []string) (ProjectAccountBindingEvidence, error) {
	snapshot, err := a.ReadCloudAccountBindings(ctx, token, scope, accounts)
	if err != nil {
		return ProjectAccountBindingEvidence{}, err
	}
	result := ProjectAccountBindingEvidence{Tenant: scope.Tenant, Project: scope.Project, AsOf: snapshot.AsOf,
		Recovery: &snapshot.Recovery, Accounts: make([]CloudAccountBindingEvidence, 0, len(accounts))}
	for _, id := range slices.Sorted(maps.Keys(snapshot.Accounts)) {
		binding := snapshot.Accounts[id]
		fingerprint := binding.Fingerprint()
		if (binding.Mode != "read_only" && binding.Mode != "write_enabled") || binding.Revision <= 0 || fingerprint == "" {
			return ProjectAccountBindingEvidence{}, ErrForbidden
		}
		result.Accounts = append(result.Accounts, CloudAccountBindingEvidence{Account: id, Owned: binding.OwnerProject == scope.Project, Provider: binding.Provider,
			Mode: binding.Mode, CredentialRevision: binding.Revision, BindingFingerprint: fingerprint})
	}
	return result, nil
}

// ReadCloudAccountBindings 从主库的同一已授权项目快照读取云账号绑定及恢复状态。
func (a AccountAdmin) ReadCloudAccountBindings(ctx context.Context, token string, scope Scope, accounts []string) (CloudAccountBindingSnapshot, error) {
	if len(accounts) == 0 || len(accounts) > CloudAccountBindingLimit {
		return CloudAccountBindingSnapshot{}, ErrAccountInvalid
	}
	snapshot := CloudAccountBindingSnapshot{Accounts: make(map[string]CloudAccountBinding, len(accounts))}
	err := pgstandby.WithPrimaryRead(ctx, a.db, func(tx *sql.Tx) error {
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
