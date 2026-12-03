package inventory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgstandby"
	"with-cloud-manager/internal/provider"
)

const MaxPreservationAssets = 128

type PreservationAsset struct {
	Name     string        `json:"name"`
	Provider string        `json:"provider"`
	Account  string        `json:"account"`
	Region   string        `json:"region"`
	Kind     provider.Kind `json:"kind"`
	AssetID  string        `json:"asset_id"`
}

type PreservationObservation struct {
	Name               string     `json:"name"`
	ScopeID            int64      `json:"scope_id,omitempty"`
	ScopeSHA256        string     `json:"scope_sha256,omitempty"`
	Current            bool       `json:"current"`
	CredentialRevision int64      `json:"credential_revision,omitempty"`
	Generation         int64      `json:"generation,omitempty"`
	RemovedCount       int64      `json:"removed_count"`
	RemovedSHA256      string     `json:"removed_sha256,omitempty"`
	MissingCount       int64      `json:"missing_candidate_count"`
	PreviousStarted    *time.Time `json:"previous_scan_started_at,omitempty"`
	PreviousCompleted  *time.Time `json:"previous_scan_completed_at,omitempty"`
	LatestStarted      *time.Time `json:"latest_scan_started_at,omitempty"`
	LatestCompleted    *time.Time `json:"latest_scan_completed_at,omitempty"`
}

type PreservationSnapshot struct {
	AsOf         time.Time                 `json:"as_of"`
	Observations []PreservationObservation `json:"observations"`
}

func ValidPreservationAssets(assets []PreservationAsset) bool {
	if len(assets) == 0 || len(assets) > MaxPreservationAssets {
		return false
	}
	names, targets := make(map[string]bool, len(assets)), make(map[[4]string]bool, len(assets))
	valid := func(value string, limit int) bool {
		return len(value) > 0 && len(value) <= limit && validInventoryText(value) &&
			strings.TrimSpace(value) == value && !strings.ContainsFunc(value, unicode.IsControl)
	}
	for _, entry := range assets {
		key := [4]string{entry.Account, entry.Region, string(entry.Kind), entry.AssetID}
		if !valid(entry.Name, 128) || !valid(entry.Provider, 128) || !valid(entry.Account, 128) ||
			!valid(entry.Region, 128) || !entry.Kind.Valid() || !valid(entry.AssetID, provider.MaxObjectIDSize) || names[entry.Name] || targets[key] {
			return false
		}
		names[entry.Name], targets[key] = true, true
	}
	return true
}

// 核对同一快照中的资产、盘点完成水位和累计移除历史，避免用墙钟划分跨快照提交。
const preservationSnapshotSQL = `WITH wanted AS MATERIALIZED (
	SELECT item->>'name' AS name,item->>'provider' AS provider,item->>'account' AS account_id,
		item->>'region' AS region,item->>'kind' AS kind,item->>'asset_id' AS external_id,position
	FROM jsonb_array_elements($3::jsonb) WITH ORDINALITY AS input(item,position)
), visible AS MATERIALIZED (
	SELECT w.position,s.scope_id,o.external_id,
		a.provider,a.remote_identity,
		(NOT s.running AND s.completed_at IS NOT NULL AND s.completed_at<=transaction_timestamp()
			AND s.completed_credential_revision=a.credential_revision AND o.seen_generation=s.generation
			AND o.removed_at IS NULL AND o.missing_generation IS NULL AND (` + projectedInventoryState + `)='observed') AS is_current,
		a.credential_revision,s.generation,s.previous_tracked_started_at,s.previous_tracked_completed_at,
		s.tracked_started_at,CASE WHEN s.tracked_completed_at=s.completed_at THEN s.tracked_completed_at END AS tracked_completed_at
	FROM wanted AS w JOIN cmp_inventory_scopes AS s ON (s.tenant_id,s.account_id,s.region,s.kind)=($1,w.account_id,w.region,w.kind)
	JOIN cmp_cloud_accounts AS a ON (a.tenant_id,a.account_id)=(s.tenant_id,s.account_id)
	JOIN cmp_inventory_objects AS o ON (o.scope_id,o.external_id)=(s.scope_id,w.external_id)` + inventoryOwnershipJoins + `
	WHERE a.provider=w.provider AND ` + assetVisibility + `
), history AS MATERIALIZED (
	SELECT h.scope_id,h.external_id,COUNT(*) FILTER (WHERE h.action='removed') AS removed_count,
		COUNT(*) FILTER (WHERE h.action='missing_candidate') AS missing_count,
		COUNT(*) FILTER (WHERE h.action='discovered') AS discovered_count,
		MIN(h.event_id::text) FILTER (WHERE h.action='discovered') AS discovery_id,
		encode(sha256(convert_to(COALESCE(string_agg(h.event_id::text,'' ORDER BY h.event_id)
			FILTER (WHERE h.action='removed'),''),'UTF8')),'hex') AS removed_sha256
	FROM cmp_inventory_history AS h JOIN visible AS v USING (scope_id,external_id)
	WHERE h.action IN ('discovered','removed','missing_candidate')
	GROUP BY h.scope_id,h.external_id
)
SELECT w.name,CASE WHEN h.discovered_count=1 THEN encode(sha256(convert_to(
		jsonb_build_array(v.scope_id,v.provider,v.remote_identity,v.external_id,h.discovery_id)::text,'UTF8')),'hex') ELSE '' END,
	COALESCE(v.scope_id,0),COALESCE(v.is_current,false),COALESCE(v.credential_revision,0),COALESCE(v.generation,0),
	COALESCE(h.removed_count,0),CASE WHEN v.scope_id IS NOT NULL THEN COALESCE(h.removed_sha256,encode(sha256(''::bytea),'hex')) ELSE '' END,
	COALESCE(h.missing_count,0),
	v.previous_tracked_started_at,v.previous_tracked_completed_at,v.tracked_started_at,v.tracked_completed_at
FROM wanted AS w LEFT JOIN visible AS v USING (position)
LEFT JOIN history AS h ON (h.scope_id,h.external_id)=(v.scope_id,v.external_id)
ORDER BY w.position`

func (s Store) InventoryPreservation(ctx context.Context, token string, scope identity.Scope, assets []PreservationAsset) (PreservationSnapshot, error) {
	if !ValidPreservationAssets(assets) {
		return PreservationSnapshot{}, ErrInvalidQuery
	}
	data, err := json.Marshal(assets)
	if err != nil {
		return PreservationSnapshot{}, err
	}
	result := PreservationSnapshot{Observations: make([]PreservationObservation, 0, len(assets))}
	err = pgstandby.WithPrimaryRead(ctx, s.db, func(tx *sql.Tx) (retErr error) {
		if _, err := readInventoryViewer(ctx, tx, token, Query{Tenant: scope.Tenant, Project: scope.Project}); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT transaction_timestamp()`).Scan(&result.AsOf); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, preservationSnapshotSQL, scope.Tenant, scope.Project, string(data))
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			var item PreservationObservation
			if err := rows.Scan(&item.Name, &item.ScopeSHA256, &item.ScopeID, &item.Current, &item.CredentialRevision, &item.Generation,
				&item.RemovedCount, &item.RemovedSHA256, &item.MissingCount, &item.PreviousStarted, &item.PreviousCompleted,
				&item.LatestStarted, &item.LatestCompleted); err != nil {
				return err
			}
			result.Observations = append(result.Observations, item)
		}
		return rows.Err()
	})
	if err != nil {
		return PreservationSnapshot{}, err
	}
	return result, nil
}
