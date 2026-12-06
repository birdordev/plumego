package operations

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgstandby"
	"with-cloud-manager/internal/provider"
)

const maxProjectRolloutAccounts = 128
const maxProjectRolloutRules = 4096

var ErrRolloutSnapshotTooLarge = errors.New("project rollout snapshot is too large")

type ProjectRolloutSnapshot struct {
	AsOf             time.Time                        `json:"as_of"`
	Tenant           string                           `json:"tenant"`
	Project          string                           `json:"project"`
	Accounts         []AccountRollout                 `json:"accounts"`
	Recovery         *dbschema.OperationRecoveryState `json:"recovery"`
	RecoveryFrozenAt time.Time                        `json:"recovery_frozen_at,omitzero"`
	RecoveryCutoffAt time.Time                        `json:"recovery_cutoff_at,omitzero"`
	ThawProofSHA256  string                           `json:"thaw_proof_sha256,omitempty"`
}

type AccountRollout struct {
	Account            string `json:"account"`
	Provider           string `json:"provider"`
	Shared             bool   `json:"shared"`
	CredentialRevision int64  `json:"credential_revision,string"`
	BindingFingerprint string `json:"binding_fingerprint,omitempty"`
	RolloutPolicy
}

func (a AccountRollout) Version() RolloutVersion {
	return RolloutVersion{PolicyRevision: a.Revision, CredentialRevision: a.CredentialRevision}
}

func (r ProjectRolloutSnapshot) Validate() error {
	if r.AsOf.IsZero() || r.Accounts == nil || !operationKey.MatchString(r.Tenant) || !operationKey.MatchString(r.Project) ||
		r.Recovery == nil || !r.Recovery.ValidAt(r.AsOf) {
		return ErrInvalidQuery
	}
	if r.RecoveryFrozenAt.IsZero() != r.RecoveryCutoffAt.IsZero() ||
		(!r.RecoveryFrozenAt.IsZero() && (r.Recovery.Generation == 0 || r.RecoveryFrozenAt.After(r.AsOf) ||
			(!r.Recovery.Frozen && (r.RecoveryFrozenAt.After(r.Recovery.ThawedAt) || r.RecoveryCutoffAt.After(r.Recovery.ThawedAt))))) {
		return ErrInvalidQuery
	}
	if r.ThawProofSHA256 != "" {
		if r.Recovery.ThawedAt.IsZero() || len(r.ThawProofSHA256) != 64 || strings.ToLower(r.ThawProofSHA256) != r.ThawProofSHA256 {
			return ErrInvalidQuery
		}
		if _, err := hex.DecodeString(r.ThawProofSHA256); err != nil {
			return ErrInvalidQuery
		}
	}
	if len(r.Accounts) > maxProjectRolloutAccounts {
		return ErrRolloutSnapshotTooLarge
	}
	seen := make(map[string]bool, len(r.Accounts))
	total := 0
	for _, a := range r.Accounts {
		if !operationKey.MatchString(a.Account) || !provider.SupportsWorkloadOperations(a.Provider) || seen[a.Account] ||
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
	err := pgstandby.WithPrimaryRead(ctx, s.db, func(tx *sql.Tx) error {
		actor, err := operationActor(ctx, tx, token, scope, identity.View)
		if err != nil {
			return err
		}
		recovery, at, err := dbschema.ReadOperationRecovery(ctx, tx)
		if err != nil {
			return err
		}
		result = ProjectRolloutSnapshot{Tenant: actor.Tenant, Project: actor.Project, Accounts: []AccountRollout{}, Recovery: &recovery, AsOf: at}
		if recovery.Generation > 0 {
			if err := tx.QueryRowContext(ctx, `SELECT frozen_event.recorded_at, f.cutoff_at, COALESCE(encode(thaw.proof_sha256,'hex'),'')
				FROM cmp_operation_recovery_fence AS f
				JOIN cmp_operation_recovery_fence_events AS frozen_event ON frozen_event.generation=f.generation AND frozen_event.action='freeze'
				LEFT JOIN cmp_operation_recovery_fence_events AS thaw ON thaw.generation=f.generation AND thaw.action='thaw'
				WHERE f.singleton AND f.generation=$1`, recovery.Generation).
				Scan(&result.RecoveryFrozenAt, &result.RecoveryCutoffAt, &result.ThawProofSHA256); err != nil {
				return err
			}
			result.RecoveryFrozenAt = result.RecoveryFrozenAt.UTC()
			result.RecoveryCutoffAt = result.RecoveryCutoffAt.UTC()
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
		a.credential_revision,COALESCE(a.remote_identity,''),a.credential_ref,COALESCE(p.revision,0),COALESCE(p.rules,'[]'::jsonb)
		FROM cmp_cloud_accounts AS a LEFT JOIN LATERAL (
			SELECT revision,rules FROM cmp_account_operation_rollouts AS p WHERE (p.tenant_id,p.account_id)=(a.tenant_id,a.account_id)
			ORDER BY revision DESC LIMIT 1
		) AS p ON true
		WHERE a.tenant_id=$1 AND a.mode='write_enabled' AND a.provider IN ($3,$4,$5,$6)
		AND (a.project_id=$2 OR EXISTS (SELECT 1 FROM cmp_cloud_account_grants AS g
			WHERE (g.tenant_id,g.account_id,g.project_id)=(a.tenant_id,a.account_id,$2) AND g.allow_write))
		ORDER BY a.account_id LIMIT $7`, result.Tenant, result.Project,
		provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS, provider.KubernetesSite, maxProjectRolloutAccounts+1)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	for rows.Next() {
		if len(result.Accounts) == maxProjectRolloutAccounts {
			return ErrRolloutSnapshotTooLarge
		}
		var account AccountRollout
		var binding identity.CloudAccountBinding
		var data []byte
		if err := rows.Scan(&account.Account, &account.Provider, &account.Shared, &account.CredentialRevision,
			&binding.RemoteIdentity, &binding.CredentialRef, &account.Revision, &data); err != nil {
			return err
		}
		binding.Provider = account.Provider
		account.BindingFingerprint = binding.Fingerprint()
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
