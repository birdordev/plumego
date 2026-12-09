package podmonitor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func (s Store) withSource(ctx context.Context, token string, scope identity.Scope, key Key, run func(*sql.Tx) error) error {
	if token == "" {
		return identity.ErrUnauthenticated
	}
	return dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectPermission(ctx, tx, token, scope, identity.View)
		if err != nil {
			return err
		}
		member, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.View)
		if err != nil {
			return err
		}
		var agent string
		err = tx.QueryRowContext(ctx, `SELECT c.agent_id`+scopeJoin+` WHERE `+scopeKey+
			` AND c.revoked_at IS NULL FOR UPDATE OF s`, scope.Tenant, scope.Project, key.Cluster, key.Namespace).Scan(&agent)
		if errors.Is(err, sql.ErrNoRows) || err == nil && (agent != actor.Principal || member.Role != "viewer") {
			return identity.ErrForbidden
		}
		if err != nil {
			return err
		}
		return run(tx)
	})
}

func (s Store) Begin(ctx context.Context, token string, scope identity.Scope, key Key, report string) (Cursor, error) {
	if !provider.ValidWorkloadUID(report) {
		return Cursor{}, ErrInvalid
	}
	var cursor Cursor
	err := s.withSource(ctx, token, scope, key, func(tx *sql.Tx) error {
		var existing string
		if err := tx.QueryRowContext(ctx, `SELECT generation,next_part,COALESCE(report_id,'')
			FROM cmp_pod_monitor_scopes s WHERE `+scopeKey, scope.Tenant, scope.Project, key.Cluster, key.Namespace).
			Scan(&cursor.Generation, &cursor.NextPart, &existing); err != nil {
			return err
		}
		if existing == report {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM cmp_pod_monitor_pods p USING cmp_pod_monitor_scopes s
			WHERE `+scopeKey+` AND (p.tenant_id,p.project_id,p.cluster_id,p.namespace)=(s.tenant_id,s.project_id,s.cluster_id,s.namespace)
			AND p.generation IS DISTINCT FROM s.published`, scope.Tenant, scope.Project, key.Cluster, key.Namespace); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `UPDATE cmp_pod_monitor_scopes s SET generation=generation+1,
			next_part=0, item_count=0, last_part=NULL, last_delta=NULL, pending_version=NULL, report_id=$5 WHERE `+scopeKey+
			` RETURNING generation,next_part`, scope.Tenant, scope.Project, key.Cluster, key.Namespace, report).
			Scan(&cursor.Generation, &cursor.NextPart)
	})
	return cursor, err
}

func (s Store) PutBatch(ctx context.Context, token string, scope identity.Scope, key Key, batch Batch) (Cursor, error) {
	if !batch.valid() {
		return Cursor{}, ErrInvalid
	}
	raw, err := json.Marshal(batch)
	if err != nil || len(raw) > MaxBatchBytes {
		return Cursor{}, ErrInvalid
	}
	digest := sha256.Sum256(raw)
	var cursor Cursor
	err = s.withSource(ctx, token, scope, key, func(tx *sql.Tx) error {
		var last []byte
		var published sql.NullInt64
		var version string
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT generation,next_part,last_part,published,COALESCE(pending_version,''),item_count
			FROM cmp_pod_monitor_scopes s WHERE `+scopeKey, scope.Tenant, scope.Project, key.Cluster, key.Namespace).
			Scan(&cursor.Generation, &cursor.NextPart, &last, &published, &version, &count); err != nil {
			return err
		}
		if cursor.Generation == batch.Generation && cursor.NextPart == batch.Part+1 && bytes.Equal(last, digest[:]) {
			return nil
		}
		if cursor.Generation != batch.Generation || cursor.NextPart != batch.Part || published.Valid && published.Int64 == batch.Generation ||
			version != "" && version != batch.Version || count+len(batch.Pods) > provider.MaxMonitoredPods {
			return ErrConflict
		}
		if err := insertPods(ctx, tx, scope, key, batch); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, `UPDATE cmp_pod_monitor_scopes s SET next_part=next_part+1, last_part=$5,
			item_count=item_count+$6, pending_version=$7,
			published=CASE WHEN $8 THEN generation ELSE published END,
			observed_at=CASE WHEN $8 THEN statement_timestamp() ELSE observed_at END,
			resource_version=CASE WHEN $8 THEN $7 ELSE resource_version END WHERE `+scopeKey+` RETURNING next_part`,
			scope.Tenant, scope.Project, key.Cluster, key.Namespace, digest[:], len(batch.Pods), batch.Version, batch.Complete).Scan(&cursor.NextPart)
		if err != nil || !batch.Complete {
			return err
		}
		return refreshInventorySummary(ctx, tx, scope, key)
	})
	return cursor, err
}

func insertPods(ctx context.Context, tx *sql.Tx, scope identity.Scope, key Key, batch Batch) error {
	rows := podRecords(batch.Pods)
	raw, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO cmp_pod_monitor_pods
		(tenant_id,project_id,cluster_id,namespace,generation,uid,name,node,state,document,state_since)
		SELECT $1,$2,$3,$4,$5,pod->>'uid',pod->>'name',COALESCE(pod->>'node',''),elements.state,pod,
			COALESCE(previous.state_since,statement_timestamp())
		FROM jsonb_to_recordset($6::jsonb) AS elements(state text,pod jsonb)
		JOIN cmp_pod_monitor_scopes s ON `+scopeKey+`
		LEFT JOIN cmp_pod_monitor_pods previous ON
			(previous.tenant_id,previous.project_id,previous.cluster_id,previous.namespace,previous.generation,previous.uid,previous.state)
			=($1,$2,$3,$4,s.published,pod->>'uid',elements.state)
			AND s.observed_at>=statement_timestamp()-interval '3 minutes'
		ON CONFLICT DO NOTHING`,
		scope.Tenant, scope.Project, key.Cluster, key.Namespace, batch.Generation, string(raw))
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && int(count) != len(rows) {
		return ErrConflict
	}
	return err
}

type podRecord struct {
	State string                `json:"state"`
	Pod   provider.MonitoredPod `json:"pod"`
}

func podRecords(pods []provider.MonitoredPod) []podRecord {
	records := make([]podRecord, len(pods))
	for i, pod := range pods {
		records[i] = podRecord{State: pod.State(), Pod: pod}
	}
	return records
}
