package inventory

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

type LoadBalancerTLSPolicySnapshot struct {
	Product, Policy, Protocol string
	Editable                  bool
}

func LoadBalancerTLSPolicy(ctx context.Context, tx *sql.Tx, target MutationTarget, change provider.LoadBalancerTLSPolicyChange) (LoadBalancerTLSPolicySnapshot, error) {
	if change.ListenerID == "" {
		return tencentCLBTLSBinding(ctx, tx, target, change.ID)
	}
	var snapshot LoadBalancerTLSPolicySnapshot
	err := tx.QueryRowContext(ctx, `SELECT o.load_balancer->>'product',item->'tls'->>'security_policy',item->>'protocol',
      COALESCE(item->'tls'->'security_policy_editable'='true'::jsonb,false)
    FROM cmp_load_balancer_configurations AS c JOIN cmp_inventory_objects AS o USING(scope_id,external_id)
    CROSS JOIN LATERAL jsonb_array_elements(c.configuration->'listeners') AS listener(item)
    WHERE (c.scope_id,c.external_id,c.credential_revision)=($1,$2,$3)
      AND item->>'id'=$4 AND item->'tls'->>'security_policy' IS NOT NULL AND o.load_balancer->>'product' IS NOT NULL`,
		target.ScopeID, change.ID, target.CredentialRevision, change.ListenerID).Scan(&snapshot.Product, &snapshot.Policy, &snapshot.Protocol, &snapshot.Editable)
	if errors.Is(err, sql.ErrNoRows) {
		return LoadBalancerTLSPolicySnapshot{}, identity.ErrAccountStale
	}
	return snapshot, err
}

func tencentCLBTLSBinding(ctx context.Context, tx *sql.Tx, target MutationTarget, id string) (LoadBalancerTLSPolicySnapshot, error) {
	snapshot := LoadBalancerTLSPolicySnapshot{Product: "tencent-clb", Protocol: "HTTPS", Editable: true}
	err := tx.QueryRowContext(ctx, `SELECT c.configuration->>'tencent_tls_config_id'
    FROM cmp_load_balancer_configurations AS c JOIN cmp_inventory_objects AS o USING(scope_id,external_id)
    WHERE (c.scope_id,c.external_id,c.credential_revision)=($1,$2,$3)
      AND o.load_balancer->>'product'='tencent-clb' AND jsonb_typeof(c.configuration->'tencent_tls_config_id')='string'`,
		target.ScopeID, id, target.CredentialRevision).Scan(&snapshot.Policy)
	if errors.Is(err, sql.ErrNoRows) {
		return LoadBalancerTLSPolicySnapshot{}, identity.ErrAccountStale
	}
	return snapshot, err
}

func RecordLoadBalancerTLSPolicy(ctx context.Context, tx *sql.Tx, scopeID int64, change provider.LoadBalancerTLSPolicyChange) error {
	if change.Product == "tencent-clb" {
		result, err := tx.ExecContext(ctx, `UPDATE cmp_load_balancer_configurations
      SET configuration=jsonb_set(configuration,'{tencent_tls_config_id}',to_jsonb($4::text),false), refresh_started_at=clock_timestamp()
      WHERE (scope_id,external_id)=($1,$2) AND configuration->>'tencent_tls_config_id' IN ($3,$4)`,
			scopeID, change.ID, change.CurrentPolicy, change.Policy)
		return checkLoadBalancerTLSPolicyUpdate(result, err)
	}
	result, err := tx.ExecContext(ctx, `UPDATE cmp_load_balancer_configurations AS c
    SET configuration=jsonb_set(c.configuration,ARRAY['listeners',(selected.position-1)::text,'tls','security_policy'],to_jsonb($5::text),false),
        refresh_started_at=clock_timestamp()
    FROM (
      SELECT listener.position
      FROM cmp_load_balancer_configurations AS saved
      CROSS JOIN LATERAL jsonb_array_elements(saved.configuration->'listeners') WITH ORDINALITY AS listener(item,position)
      WHERE (saved.scope_id,saved.external_id)=($1,$2) AND item->>'id'=$3 AND item->'tls'->>'security_policy' IN ($4,$5)
    ) AS selected WHERE (c.scope_id,c.external_id)=($1,$2)`,
		scopeID, change.ID, change.ListenerID, change.CurrentPolicy, change.Policy)
	return checkLoadBalancerTLSPolicyUpdate(result, err)
}

func checkLoadBalancerTLSPolicyUpdate(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err == nil && rows != 1 {
		return identity.ErrAccountStale
	}
	return err
}
