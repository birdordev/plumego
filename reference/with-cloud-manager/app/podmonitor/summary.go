package podmonitor

import (
	"context"
	"database/sql"
	"encoding/json"

	"with-cloud-manager/internal/identity"
)

const OverviewMigration = "0383_pod_overview"

const stateCounts = `count(*),count(*) FILTER (WHERE p.state='ready'),
	count(*) FILTER (WHERE p.state='unhealthy'),count(*) FILTER (WHERE p.state='pending'),
	count(*) FILTER (WHERE p.state='unknown'),count(*) FILTER (WHERE p.state='terminating'),
	count(*) FILTER (WHERE p.state='completed')`

const overviewUsageSource = ` FROM cmp_pod_monitor_usage m JOIN cmp_pod_monitor_scopes s USING (tenant_id,project_id,cluster_id,namespace)
	JOIN cmp_pod_monitor_pods p ON (p.tenant_id,p.project_id,p.cluster_id,p.namespace,p.generation,p.uid)=
	(s.tenant_id,s.project_id,s.cluster_id,s.namespace,s.published,m.pod_uid)
	WHERE ` + scopeKey + ` AND m.report_at=s.metrics_at AND m.sampled_at>=statement_timestamp()-interval '3 minutes'`

func refreshStateSummary(ctx context.Context, tx *sql.Tx, scope identity.Scope, key Key) error {
	_, err := tx.ExecContext(ctx, `UPDATE cmp_pod_monitor_scopes s SET state_counts=
		(SELECT ARRAY[`+stateCounts+`]::integer[]`+podJoin+`) WHERE `+scopeKey,
		scope.Tenant, scope.Project, key.Cluster, key.Namespace)
	return err
}

func refreshUsageSummary(ctx context.Context, tx *sql.Tx, scope identity.Scope, key Key) error {
	_, err := tx.ExecContext(ctx, `UPDATE cmp_pod_monitor_scopes s SET (usage_summary,usage_summary_until)=
		(SELECT jsonb_build_object('measured',count(DISTINCT m.pod_uid),'usage',
			CASE WHEN count(*)>0 THEN jsonb_build_object('sampled_at',max(m.sampled_at),'cpu_milli',sum(m.cpu_milli),
				'memory_bytes',sum(m.memory_bytes),'containers',count(*)) END),
			COALESCE(min(m.sampled_at)+interval '3 minutes','infinity'::timestamptz)`+overviewUsageSource+`)
		WHERE `+scopeKey, scope.Tenant, scope.Project, key.Cluster, key.Namespace)
	return err
}

func refreshInventorySummary(ctx context.Context, tx *sql.Tx, scope identity.Scope, key Key) error {
	if err := refreshStateSummary(ctx, tx, scope, key); err != nil {
		return err
	}
	return refreshUsageSummary(ctx, tx, scope, key)
}

func readOverviewSummary(ctx context.Context, tx *sql.Tx, req request, result *Overview) error {
	values := scopeArgs(req)
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(s.state_counts[1],-1),COALESCE(s.state_counts[2],0),
		COALESCE(s.state_counts[3],0),COALESCE(s.state_counts[4],0),COALESCE(s.state_counts[5],0),
		COALESCE(s.state_counts[6],0),COALESCE(s.state_counts[7],0),
		CASE WHEN s.usage_summary_until>statement_timestamp() THEN s.usage_summary END
		FROM cmp_pod_monitor_scopes s WHERE `+scopeKey, values...).
		Scan(&result.Total, &result.Ready, &result.Unhealthy, &result.Pending, &result.Unknown, &result.Terminating, &result.Completed, &raw)
	if err != nil {
		return err
	}
	if result.Total < 0 {
		err = tx.QueryRowContext(ctx, "SELECT "+stateCounts+podJoin, values...).
			Scan(&result.Total, &result.Ready, &result.Unhealthy, &result.Pending, &result.Unknown, &result.Terminating, &result.Completed)
		if err != nil {
			return err
		}
	}
	if raw != nil {
		return json.Unmarshal(raw, result)
	}
	var usage Usage
	var at sql.NullTime
	var cpu, memory sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT max(m.sampled_at),sum(m.cpu_milli),sum(m.memory_bytes),count(*),count(DISTINCT m.pod_uid)`+
		overviewUsageSource, values...).Scan(&at, &cpu, &memory, &usage.Containers, &result.Measured)
	if err == nil && at.Valid && cpu.Valid && memory.Valid {
		usage.At, usage.CPU, usage.Memory = at.Time, cpu.Int64, memory.Int64
		result.Usage = &usage
	}
	return err
}
