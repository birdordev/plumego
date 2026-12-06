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

func RecordLoadBalancerTLSPolicy(ctx context.Context, tx *sql.Tx, scopeID int64, change provider.LoadBalancerTLSPolicyChange) error {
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
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err == nil && rows != 1 {
		return identity.ErrAccountStale
	}
	return err
}
