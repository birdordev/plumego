package inventory

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgretry"
	"with-cloud-manager/internal/provider"
)

const maxTagAssignmentRules = 128

type TagAssignmentRule struct {
	Key           string `json:"key"`
	Value         string `json:"value"`
	TargetProject string `json:"target_project"`
}

type TagAssignmentPolicy struct {
	Revision        int64                  `json:"revision,string"`
	AccountRevision int64                  `json:"account_revision,string"`
	Rules           []TagAssignmentRule    `json:"rules"`
	RemoteKind      string                 `json:"remote_project_kind,omitempty"`
	Bindings        []RemoteProjectBinding `json:"remote_project_bindings"`
}

type TagAssignmentInput struct {
	AccountRevision int64                  `json:"account_revision,string"`
	Rules           []TagAssignmentRule    `json:"rules"`
	Bindings        []RemoteProjectBinding `json:"remote_project_bindings,omitempty"`
}

func (input TagAssignmentInput) normalizedRules() ([]TagAssignmentRule, bool) {
	if input.AccountRevision < 1 || input.Rules == nil || len(input.Rules) > maxTagAssignmentRules {
		return nil, false
	}
	rules := slices.Clone(input.Rules)
	slices.SortFunc(rules, func(a, b TagAssignmentRule) int {
		return cmp.Or(cmp.Compare(a.Key, b.Key), cmp.Compare(a.Value, b.Value))
	})
	for i, rule := range rules {
		if rule.Key == "" || len(rule.Key) > 128 || len(rule.Value) > 256 || rule.TargetProject == "" ||
			len(rule.TargetProject) > 256 || strings.IndexFunc(rule.Key+rule.Value+rule.TargetProject, unicode.IsControl) >= 0 ||
			(i > 0 && rules[i-1].Key == rule.Key && rules[i-1].Value == rule.Value) {
			return nil, false
		}
	}
	return rules, true
}

func (s Store) GetTagAssignmentPolicy(ctx context.Context, token string, scope TagPolicyScope, account string) (TagAssignmentPolicy, error) {
	if !scope.valid() || !validTagAssignmentAccount(account) {
		return TagAssignmentPolicy{}, identity.ErrAccountInvalid
	}
	var policy TagAssignmentPolicy
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, func(tx *sql.Tx) error {
		actor, err := authorizeTagGovernance(ctx, identity.NewStore(tx), token, scope)
		if err != nil {
			return err
		}
		_, err = loadTagAssignmentAccount(ctx, tx, actor, account, false, &policy)
		if err != nil {
			return err
		}
		return readTagAssignmentPolicy(ctx, tx, actor, account, &policy)
	})
	return policy, err
}

func (s Store) ReplaceTagAssignmentPolicy(ctx context.Context, token string, scope TagPolicyScope, account string,
	expected int64, input TagAssignmentInput,
) (TagAssignmentPolicy, error) {
	rules, valid := input.normalizedRules()
	if !valid || !scope.valid() || !validTagAssignmentAccount(account) || expected < 0 {
		return TagAssignmentPolicy{}, identity.ErrAccountInvalid
	}
	var policy TagAssignmentPolicy
	err := pgretry.Retry(ctx, func(ctx context.Context) error {
		return dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
			actor, err := authorizeTagGovernance(ctx, identity.NewStore(tx), token, scope)
			if err != nil {
				return err
			}
			vendor, err := loadTagAssignmentAccount(ctx, tx, actor, account, true, &policy)
			if err != nil {
				return err
			}
			if policy.AccountRevision != input.AccountRevision {
				return identity.ErrAccountStale
			}
			var revision int64
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT revision FROM cmp_asset_tag_rule_sets
				WHERE (tenant_id,account_id)=($1,$2) FOR UPDATE),0)`, actor.Tenant, account).Scan(&revision); err != nil {
				return err
			}
			if revision != expected {
				return identity.ErrAccountStale
			}
			if err := readTagAssignmentPolicy(ctx, tx, actor, account, &policy); err != nil {
				return err
			}
			bindings, valid := normalizeRemoteBindings(vendor, input.Bindings)
			if !valid {
				return identity.ErrAccountInvalid
			}
			if bindings == nil {
				bindings = policy.Bindings
			}
			if slices.Equal(policy.Rules, rules) && slices.Equal(policy.Bindings, bindings) {
				return nil
			}
			if err := authorizeAssignmentTargets(ctx, tx, actor, account, assignmentProjects(policy.Rules, policy.Bindings),
				assignmentProjects(rules, bindings)); err != nil {
				return err
			}
			if !slices.Equal(policy.Rules, rules) {
				if err := writeTagAssignmentRules(ctx, tx, actor, account, rules); err != nil {
					return err
				}
			}
			if !slices.Equal(policy.Bindings, bindings) {
				if err := writeRemoteProjectBindings(ctx, tx, actor, account, bindings); err != nil {
					return err
				}
			}
			if err := readTagAssignmentPolicy(ctx, tx, actor, account, &policy); err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
				(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,revision,occurred_at)
				VALUES ($1,$2,'account','publish_tag_assignment',$3,'cloud-account',$3,$4,$5,clock_timestamp())`,
				actor.Tenant, actor.Project, account, actor.Principal, policy.Revision)
			return err
		})
	})
	return policy, err
}

func validTagAssignmentAccount(account string) bool {
	return account != "" && len(account) <= 256 && strings.IndexFunc(account, unicode.IsControl) < 0
}

func loadTagAssignmentAccount(ctx context.Context, tx *sql.Tx, actor identity.Scope, account string, lock bool, policy *TagAssignmentPolicy) (string, error) {
	query := `SELECT credential_revision,provider FROM cmp_cloud_accounts WHERE (tenant_id,project_id,account_id)=($1,$2,$3)`
	if lock {
		query += " FOR UPDATE"
	}
	var vendor string
	err := tx.QueryRowContext(ctx, query, actor.Tenant, actor.Project, account).Scan(&policy.AccountRevision, &vendor)
	if errors.Is(err, sql.ErrNoRows) {
		return "", identity.ErrForbidden
	}
	policy.RemoteKind = provider.RemoteProjectKind(vendor)
	return vendor, err
}

func readTagAssignmentPolicy(ctx context.Context, tx *sql.Tx, actor identity.Scope, account string, policy *TagAssignmentPolicy) error {
	var raw, bindings []byte
	err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT revision FROM cmp_asset_tag_rule_sets WHERE (tenant_id,account_id)=($1,$2)),0),
		COALESCE((SELECT jsonb_agg(jsonb_build_object('key',tag_key,'value',tag_value,'target_project',project_id)
		  ORDER BY tag_key COLLATE "C",tag_value COLLATE "C") FROM cmp_asset_tag_rules WHERE (tenant_id,account_id)=($1,$2)),'[]'::jsonb),
		COALESCE((SELECT jsonb_agg(jsonb_build_object('remote_project',remote_project,'target_project',project_id)
		  ORDER BY remote_project COLLATE "C") FROM cmp_asset_remote_project_bindings WHERE (tenant_id,account_id)=($1,$2)),'[]'::jsonb)`,
		actor.Tenant, account).Scan(&policy.Revision, &raw, &bindings)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &policy.Rules); err != nil {
		return err
	}
	return json.Unmarshal(bindings, &policy.Bindings)
}
