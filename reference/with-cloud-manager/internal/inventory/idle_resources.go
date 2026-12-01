package inventory

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"time"

	"with-cloud-manager/internal/provider"
)

const IdleResourceEvidenceMigration = "0251_idle_resource_evidence"

type IdleResource struct {
	Account     string        `json:"account"`
	Provider    string        `json:"provider"`
	Region      string        `json:"region"`
	Kind        provider.Kind `json:"kind"`
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	ObservedAt  time.Time     `json:"observed_at"`
	CompletedAt time.Time     `json:"completed_at"`
	SizeGiB     *int          `json:"size_gib,omitempty"`
}

type IdleResources struct {
	Items []IdleResource `json:"items"`
	Next  string         `json:"next,omitempty"`
}

func idleResourceKind(kind provider.Kind) bool {
	return kind == provider.Volume || kind == provider.ElasticIP
}

func (s Store) IdleResources(ctx context.Context, token string, q Query) (IdleResources, error) {
	if q.Search != "" || (q.Kind != "" && !idleResourceKind(q.Kind)) || !validInventoryText(q.Account) || !validInventoryText(q.Region) {
		return IdleResources{}, ErrInvalidQuery
	}
	q.Search = "idle-resource/v1"
	p, err := queryPosition(q)
	if err != nil || (p.Account != "" && !idleResourceKind(p.Kind)) || !validInventoryText(p.Account) || !validInventoryText(p.Region) || !validInventoryText(p.ID) {
		return IdleResources{}, ErrInvalidQuery
	}
	result := IdleResources{Items: make([]IdleResource, 0, q.Limit)}
	err = s.readProject(ctx, token, q, func(tx *sql.Tx) error {
		return listIdleResources(ctx, tx, q, p, &result)
	})
	if err != nil {
		return IdleResources{}, err
	}
	return result, nil
}

const idleResourceSQL = `SELECT s.account_id,a.provider,s.region,s.kind,page.external_id,page.name,page.observed_at,
	s.completed_at,page.size_gib
FROM cmp_inventory_scopes AS s JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
CROSS JOIN LATERAL (
	SELECT o.external_id,o.name,o.observed_at,(o.volume_details->>'size_gib')::integer AS size_gib
	FROM cmp_inventory_objects AS o` + directInventoryOwnershipJoins + `
	WHERE o.scope_id=s.scope_id AND o.idle_candidate_at IS NOT NULL AND o.idle_candidate_at=o.observed_at
	  AND o.observed_at<=s.completed_at AND o.observed_at>statement_timestamp()-interval '30 hours'
	  AND o.seen_generation=s.generation AND o.removed_at IS NULL AND o.missing_generation IS NULL
	  AND ` + directAssetVisibility + `
	  AND (CASE WHEN s.kind='volume' THEN NOT (o.links @> '[{"relation":"attached_to"}]') ELSE o.links='[]'::jsonb END)
	  AND ($6='' OR (s.account_id,s.region,s.kind,o.external_id)>($6,$7,$8,$9))
	  AND NOT EXISTS (SELECT FROM cmp_instance_operations AS op WHERE op.status IN ` + activeAssetWriteStatuses + `
	    AND ((op.scope_id,op.external_id)=(s.scope_id,o.external_id) OR (op.volume_scope_id,op.volume_id)=(s.scope_id,o.external_id)))
	  AND NOT EXISTS (SELECT FROM cmp_network_intents AS intent JOIN cmp_instance_operations AS op USING(operation_id)
	    WHERE (intent.parent_scope_id,intent.parent_id)=(s.scope_id,o.external_id) AND op.status IN ` + activeAssetWriteStatuses + `)
	ORDER BY o.external_id LIMIT $10
) AS page
WHERE s.tenant_id=$1 AND a.provider IN ('tencent-cvm','alibaba-ecs','huawei-ecs') AND a.mode IN ('read_only','write_enabled')
  AND s.kind IN ('volume','elastic-ip') AND NOT s.running AND s.cursor=''
  AND s.credential_revision=a.credential_revision AND s.completed_credential_revision=a.credential_revision
  AND s.completed_at>statement_timestamp()-interval '30 hours'
  AND ($3='' OR s.account_id=$3) AND ($4='' OR s.region=$4) AND ($5='' OR s.kind=$5)
  AND ($6='' OR (s.account_id,s.region,s.kind)>=($6,$7,$8))
ORDER BY s.account_id,s.region,s.kind,page.external_id LIMIT $10`

func listIdleResources(ctx context.Context, tx *sql.Tx, q Query, p position, result *IdleResources) error {
	rows, err := tx.QueryContext(ctx, idleResourceSQL,
		q.Tenant, q.Project, q.Account, q.Region, q.Kind, p.Account, p.Region, p.Kind, p.ID, q.Limit+1)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if len(result.Items) == q.Limit {
			last := result.Items[q.Limit-1]
			cursor, err := json.Marshal(position{Filter: p.Filter, Account: last.Account, Region: last.Region, Kind: last.Kind, ID: last.ID})
			if err != nil {
				return err
			}
			result.Next = base64.RawURLEncoding.EncodeToString(cursor)
			break
		}
		var row IdleResource
		if err := rows.Scan(&row.Account, &row.Provider, &row.Region, &row.Kind, &row.ID, &row.Name,
			&row.ObservedAt, &row.CompletedAt, &row.SizeGiB); err != nil {
			return err
		}
		result.Items = append(result.Items, row)
	}
	return rows.Err()
}
