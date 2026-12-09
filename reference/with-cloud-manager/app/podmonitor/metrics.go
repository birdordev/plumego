package podmonitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

const MetricsMigration = "0380_pod_metrics"
const MetricBatchSize = 200
const usageRoute = NamespaceRoute + "/usage"
const overviewRoute = NamespaceRoute + "/overview"
const seriesRoute = NamespaceRoute + "/series"

type Metric struct {
	Name      string    `json:"name"`
	Container string    `json:"container"`
	Sampled   time.Time `json:"sampled_at"`
	WindowMS  int64     `json:"window_ms"`
	CPU       int64     `json:"cpu_milli"`
	Memory    int64     `json:"memory_bytes"`
}

type MetricsReport struct {
	At       time.Time `json:"report_at"`
	Complete bool      `json:"complete"`
	Samples  []Metric  `json:"samples"`
}

type Usage struct {
	At         time.Time `json:"sampled_at"`
	CPU        int64     `json:"cpu_milli"`
	Memory     int64     `json:"memory_bytes"`
	Containers int       `json:"containers"`
}

type Overview struct {
	Scope       Scope  `json:"scope"`
	Total       int    `json:"total"`
	Ready       int    `json:"ready"`
	Unhealthy   int    `json:"unhealthy"`
	Pending     int    `json:"pending"`
	Unknown     int    `json:"unknown"`
	Terminating int    `json:"terminating"`
	Completed   int    `json:"completed"`
	Measured    int    `json:"measured"`
	Usage       *Usage `json:"usage,omitempty"`
}

type Point struct {
	Value    *float64  `json:"value,omitempty"`
	At       time.Time `json:"at"`
	CPU      int64     `json:"cpu_milli"`
	Memory   int64     `json:"memory_bytes"`
	Measured int       `json:"measured"`
}

type Series struct {
	Points []Point `json:"points"`
	Step   int     `json:"step_seconds"`
	Source string  `json:"source"`
}

func (r MetricsReport) valid(now time.Time) bool {
	if r.At.IsZero() || r.At.Before(now.Add(-5*time.Minute)) || r.At.After(now.Add(30*time.Second)) ||
		r.Samples == nil || len(r.Samples) > MetricBatchSize || len(r.Samples) == 0 && !r.Complete {
		return false
	}
	seen := map[[2]string]bool{}
	for _, sample := range r.Samples {
		key := [2]string{sample.Name, sample.Container}
		if !provider.ValidWorkloadName(sample.Name) || !provider.ValidWorkloadNamespace(sample.Container) || seen[key] ||
			sample.Sampled.IsZero() || sample.Sampled.Before(r.At.Add(-3*time.Minute)) || sample.Sampled.After(r.At.Add(30*time.Second)) ||
			sample.WindowMS < 1 || sample.WindowMS > 300000 || sample.CPU < 0 || sample.CPU > 100000000 || sample.Memory < 0 || sample.Memory >= 1<<47 {
			return false
		}
		seen[key] = true
	}
	return true
}

func (s Store) PublishUsage(ctx context.Context, token string, scope identity.Scope, key Key, report MetricsReport) (map[string]int, error) {
	if !report.valid(time.Now()) {
		return nil, ErrInvalid
	}
	result := map[string]int{"samples": len(report.Samples)}
	err := s.withSource(ctx, token, scope, key, func(tx *sql.Tx) error {
		var current, pending sql.NullTime
		if err := tx.QueryRowContext(ctx, `SELECT metrics_at,metrics_pending_at FROM cmp_pod_monitor_scopes s WHERE `+scopeKey,
			scope.Tenant, scope.Project, key.Cluster, key.Namespace).Scan(&current, &pending); err != nil {
			return err
		}
		at := report.At.Truncate(time.Microsecond)
		if current.Valid && !at.After(current.Time) {
			if report.Complete && at.Equal(current.Time) {
				return nil
			}
			return ErrConflict
		}
		if pending.Valid && at.Before(pending.Time) {
			return ErrConflict
		}
		if !pending.Valid || at.After(pending.Time) {
			_, err := tx.ExecContext(ctx, `DELETE FROM cmp_pod_monitor_usage m USING cmp_pod_monitor_scopes s WHERE `+scopeKey+
				` AND (m.tenant_id,m.project_id,m.cluster_id,m.namespace)=(s.tenant_id,s.project_id,s.cluster_id,s.namespace)
				AND m.report_at IS DISTINCT FROM s.metrics_at`, scope.Tenant, scope.Project, key.Cluster, key.Namespace)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `UPDATE cmp_pod_monitor_scopes s SET metrics_pending_at=$5 WHERE `+scopeKey,
				scope.Tenant, scope.Project, key.Cluster, key.Namespace, at)
			if err != nil {
				return err
			}
		}
		if err := insertUsage(ctx, tx, scope, key, report); err != nil {
			return err
		}
		if !report.Complete {
			return nil
		}
		return completeUsage(ctx, tx, scope, key, at)
	})
	return result, err
}

func insertUsage(ctx context.Context, tx *sql.Tx, scope identity.Scope, key Key, report MetricsReport) error {
	raw, err := json.Marshal(report.Samples)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cmp_pod_monitor_usage
		(tenant_id,project_id,cluster_id,namespace,report_at,pod_uid,container,sampled_at,window_ms,cpu_milli,memory_bytes)
		SELECT $1,$2,$3,$4,$5,p.uid,m.container,m.sampled_at,m.window_ms,m.cpu_milli,m.memory_bytes
		FROM jsonb_to_recordset($6::jsonb) AS m(name text,container text,sampled_at timestamptz,window_ms bigint,cpu_milli bigint,memory_bytes bigint)
		JOIN cmp_pod_monitor_pods p ON (p.tenant_id,p.project_id,p.cluster_id,p.namespace,p.name)=($1,$2,$3,$4,m.name)
		JOIN cmp_pod_monitor_scopes s ON `+scopeKey+` AND s.published=p.generation
		WHERE (p.document->>'created_at')::timestamptz <= m.sampled_at-m.window_ms*interval '1 millisecond'
		  AND p.document->'containers' @> jsonb_build_array(jsonb_build_object('name',m.container))
		  AND p.state IN ('ready','unhealthy','pending')
		ON CONFLICT DO NOTHING`, scope.Tenant, scope.Project, key.Cluster, key.Namespace, report.At.Truncate(time.Microsecond), string(raw))
	return err
}

func completeUsage(ctx context.Context, tx *sql.Tx, scope identity.Scope, key Key, at time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_pod_monitor_rollups
		(tenant_id,project_id,cluster_id,namespace,bucket,measured,cpu_milli,memory_bytes)
		SELECT $1,$2,$3,$4,date_bin(interval '1 minute',$5::timestamptz,'2000-01-01 UTC'::timestamptz),
			count(DISTINCT pod_uid),sum(cpu_milli),sum(memory_bytes)
		FROM cmp_pod_monitor_usage WHERE (tenant_id,project_id,cluster_id,namespace,report_at)=($1,$2,$3,$4,$5)
		ON CONFLICT (tenant_id,project_id,cluster_id,namespace,bucket) DO UPDATE SET
			measured=excluded.measured,cpu_milli=excluded.cpu_milli,memory_bytes=excluded.memory_bytes`, scope.Tenant, scope.Project, key.Cluster, key.Namespace, at)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE cmp_pod_monitor_scopes s SET metrics_at=$5,metrics_pending_at=NULL WHERE `+scopeKey,
		scope.Tenant, scope.Project, key.Cluster, key.Namespace, at)
	if err != nil {
		return err
	}
	if err := refreshUsageSummary(ctx, tx, scope, key); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM cmp_pod_monitor_rollups WHERE
		(tenant_id,project_id,cluster_id,namespace)=($1,$2,$3,$4) AND bucket<statement_timestamp()-interval '7 days'`,
		scope.Tenant, scope.Project, key.Cluster, key.Namespace)
	return err
}

func (s Store) putUsage(ctx context.Context, r *http.Request, req request) (any, error) {
	var body MetricsReport
	if err := decode(r, &body, MaxBatchBytes); err != nil {
		return nil, err
	}
	return s.PublishUsage(ctx, req.token, req.scope, req.key, body)
}
