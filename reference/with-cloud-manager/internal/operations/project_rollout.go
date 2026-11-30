package operations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgstandby"
	"with-cloud-manager/internal/provider"
)

const maxProjectRolloutAccounts = 128
const maxProjectRolloutRules = 4096

var ErrRolloutSnapshotTooLarge = errors.New("project rollout snapshot is too large")

type ProjectRolloutSnapshot struct {
	AsOf     time.Time        `json:"as_of"`
	Tenant   string           `json:"tenant"`
	Project  string           `json:"project"`
	Accounts []AccountRollout `json:"accounts"`
	Recovery *RolloutRecovery `json:"recovery"`
}

type RolloutRecovery struct {
	Generation int64      `json:"generation,string"`
	Frozen     bool       `json:"frozen"`
	ThawedAt   *time.Time `json:"thawed_at,omitempty"`
}

func (r RolloutRecovery) valid(asOf time.Time) bool {
	switch {
	case r.Generation < 0:
		return false
	case r.Generation == 0:
		return !r.Frozen && r.ThawedAt == nil
	case r.Frozen:
		return r.ThawedAt == nil
	default:
		return r.ThawedAt != nil && !r.ThawedAt.IsZero() && !r.ThawedAt.After(asOf)
	}
}

type AccountRollout struct {
	Account            string `json:"account"`
	Provider           string `json:"provider"`
	Shared             bool   `json:"shared"`
	CredentialRevision int64  `json:"credential_revision,string"`
	RolloutPolicy
}

func (a AccountRollout) Version() RolloutVersion {
	return RolloutVersion{PolicyRevision: a.Revision, CredentialRevision: a.CredentialRevision}
}

func (r ProjectRolloutSnapshot) Validate() error {
	if r.AsOf.IsZero() || r.Accounts == nil || !operationKey.MatchString(r.Tenant) || !operationKey.MatchString(r.Project) ||
		r.Recovery == nil || !r.Recovery.valid(r.AsOf) {
		return ErrInvalidQuery
	}
	if len(r.Accounts) > maxProjectRolloutAccounts {
		return ErrRolloutSnapshotTooLarge
	}
	seen := make(map[string]bool, len(r.Accounts))
	total := 0
	for _, a := range r.Accounts {
		if !operationKey.MatchString(a.Account) || !publicCloudProvider(a.Provider) || seen[a.Account] ||
			a.CredentialRevision < 1 || a.Revision < 0 || (a.Revision == 0 && len(a.Rules) != 0) {
			return ErrInvalidQuery
		}
		if _, err := normalizeRollout(a.Rules); err != nil {
			return err
		}
		seen[a.Account] = true
		total += len(a.Rules)
		if total > maxProjectRolloutRules {
			return ErrRolloutSnapshotTooLarge
		}
	}
	return nil
}

func (s Store) ProjectRollout(ctx context.Context, token string, scope identity.Scope) (ProjectRolloutSnapshot, error) {
	var result ProjectRolloutSnapshot
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		if err := pgstandby.RequirePrimary(ctx, tx); err != nil {
			return err
		}
		actor, err := operationActor(ctx, tx, token, scope, identity.View)
		if err != nil {
			return err
		}
		result = ProjectRolloutSnapshot{Tenant: actor.Tenant, Project: actor.Project, Accounts: []AccountRollout{}, Recovery: &RolloutRecovery{}}
		if err := tx.QueryRowContext(ctx, `SELECT transaction_timestamp(),f.generation,f.frozen,thaw.recorded_at
			FROM cmp_operation_recovery_fence AS f
			LEFT JOIN cmp_operation_recovery_fence_events AS thaw ON thaw.generation=f.generation AND thaw.action='thaw'
			WHERE f.singleton`).Scan(&result.AsOf, &result.Recovery.Generation, &result.Recovery.Frozen, &result.Recovery.ThawedAt); err != nil {
			return err
		}
		return readProjectRollout(ctx, tx, &result)
	})
	if err != nil {
		return ProjectRolloutSnapshot{}, err
	}
	return result, nil
}

func readProjectRollout(ctx context.Context, tx *sql.Tx, result *ProjectRolloutSnapshot) (retErr error) {
	rows, err := tx.QueryContext(ctx, `SELECT a.account_id,a.provider,a.project_id<>$2,
		a.credential_revision,COALESCE(p.revision,0),COALESCE(p.rules,'[]'::jsonb)
		FROM cmp_cloud_accounts AS a LEFT JOIN LATERAL (
			SELECT revision,rules FROM cmp_account_operation_rollouts AS p WHERE (p.tenant_id,p.account_id)=(a.tenant_id,a.account_id)
			ORDER BY revision DESC LIMIT 1
		) AS p ON true
		WHERE a.tenant_id=$1 AND a.mode='write_enabled' AND a.provider IN ($3,$4,$5)
		AND (a.project_id=$2 OR EXISTS (SELECT 1 FROM cmp_cloud_account_grants AS g
			WHERE (g.tenant_id,g.account_id,g.project_id)=(a.tenant_id,a.account_id,$2) AND g.allow_write))
		ORDER BY a.account_id LIMIT $6`, result.Tenant, result.Project,
		provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS, maxProjectRolloutAccounts+1)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	for rows.Next() {
		if len(result.Accounts) == maxProjectRolloutAccounts {
			return ErrRolloutSnapshotTooLarge
		}
		var account AccountRollout
		var data []byte
		if err := rows.Scan(&account.Account, &account.Provider, &account.Shared, &account.CredentialRevision, &account.Revision, &data); err != nil {
			return err
		}
		if err := json.Unmarshal(data, &account.Rules); err != nil {
			return err
		}
		result.Accounts = append(result.Accounts, account)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return result.Validate()
}
