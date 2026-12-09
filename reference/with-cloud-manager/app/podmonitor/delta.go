package podmonitor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

const DeltaMigration = "0379_pod_monitor_deltas"

type Delta struct {
	Generation int64                   `json:"generation"`
	Previous   string                  `json:"previous"`
	Version    string                  `json:"resource_version"`
	Pods       []provider.MonitoredPod `json:"pods"`
	Removed    []string                `json:"removed"`
}

func (d Delta) valid() bool {
	if d.Generation < 1 || !validVersion(d.Previous) || !validVersion(d.Version) || len(d.Pods)+len(d.Removed) > BatchSize ||
		d.Previous == d.Version && len(d.Pods)+len(d.Removed) > 0 {
		return false
	}
	seen := map[string]bool{}
	for _, p := range d.Pods {
		if !p.Valid() || seen[p.UID] {
			return false
		}
		seen[p.UID] = true
	}
	for _, uid := range d.Removed {
		if !provider.ValidWorkloadUID(uid) || seen[uid] {
			return false
		}
		seen[uid] = true
	}
	return true
}

func (s Store) ApplyDelta(ctx context.Context, token string, scope identity.Scope, key Key, delta Delta) (Cursor, error) {
	if !delta.valid() {
		return Cursor{}, ErrInvalid
	}
	raw, err := json.Marshal(delta)
	if err != nil || len(raw) > MaxBatchBytes {
		return Cursor{}, ErrInvalid
	}
	digest := sha256.Sum256(raw)
	var cursor Cursor
	err = s.withSource(ctx, token, scope, key, func(tx *sql.Tx) error {
		var active bool
		var version string
		var last []byte
		if err := tx.QueryRowContext(ctx, `SELECT generation,next_part,COALESCE(published=generation,false),
			COALESCE(resource_version,''),last_delta FROM cmp_pod_monitor_scopes s WHERE `+scopeKey,
			scope.Tenant, scope.Project, key.Cluster, key.Namespace).Scan(&cursor.Generation, &cursor.NextPart, &active, &version, &last); err != nil {
			return err
		}
		if !active || cursor.Generation != delta.Generation {
			return ErrConflict
		}
		if delta.Previous != delta.Version && version == delta.Version && bytes.Equal(last, digest[:]) {
			return nil
		}
		if version != delta.Previous {
			return ErrConflict
		}
		if len(delta.Pods) > 0 || len(delta.Removed) > 0 {
			if err := mutatePods(ctx, tx, scope, key, delta); err != nil {
				return err
			}
			if err := refreshStateSummary(ctx, tx, scope, key); err != nil {
				return err
			}
			if len(delta.Removed) > 0 {
				if err := refreshUsageSummary(ctx, tx, scope, key); err != nil {
					return err
				}
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE cmp_pod_monitor_scopes s SET resource_version=$5,
			observed_at=statement_timestamp(),last_delta=$6 WHERE `+scopeKey,
			scope.Tenant, scope.Project, key.Cluster, key.Namespace, delta.Version, digest[:])
		return err
	})
	return cursor, err
}

func mutatePods(ctx context.Context, tx *sql.Tx, scope identity.Scope, key Key, delta Delta) error {
	raw, err := json.Marshal(delta.Removed)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM cmp_pod_monitor_pods p WHERE
		(p.tenant_id,p.project_id,p.cluster_id,p.namespace,p.generation)=($1,$2,$3,$4,$5) AND
		uid IN (SELECT jsonb_array_elements_text(COALESCE(NULLIF($6::jsonb,'null'::jsonb),'[]'::jsonb)))`,
		scope.Tenant, scope.Project, key.Cluster, key.Namespace, delta.Generation, string(raw))
	if err != nil {
		return err
	}
	rows := podRecords(delta.Pods)
	data, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cmp_pod_monitor_pods
		(tenant_id,project_id,cluster_id,namespace,generation,uid,name,node,state,document)
		SELECT $1,$2,$3,$4,$5,pod->>'uid',pod->>'name',COALESCE(pod->>'node',''),state,pod
		FROM jsonb_to_recordset($6::jsonb) AS elements(state text,pod jsonb)
		ON CONFLICT (tenant_id,project_id,cluster_id,namespace,generation,uid) DO UPDATE SET
			name=excluded.name,node=excluded.node,state=excluded.state,document=excluded.document,
			state_since=CASE WHEN cmp_pod_monitor_pods.state=excluded.state
				THEN cmp_pod_monitor_pods.state_since ELSE statement_timestamp() END`,
		scope.Tenant, scope.Project, key.Cluster, key.Namespace, delta.Generation, string(data))
	if err != nil {
		return err
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM cmp_pod_monitor_pods p WHERE
		(p.tenant_id,p.project_id,p.cluster_id,p.namespace,p.generation)=($1,$2,$3,$4,$5)`,
		scope.Tenant, scope.Project, key.Cluster, key.Namespace, delta.Generation).Scan(&count); err != nil {
		return err
	}
	if count > provider.MaxMonitoredPods {
		return ErrConflict
	}
	return nil
}

func (s Store) putDelta(ctx context.Context, r *http.Request, req request) (any, error) {
	var delta Delta
	if err := decode(r, &delta, MaxBatchBytes); err != nil {
		return nil, err
	}
	return s.ApplyDelta(ctx, req.token, req.scope, req.key, delta)
}
