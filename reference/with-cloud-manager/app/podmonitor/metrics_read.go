package podmonitor

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func (s Store) overview(ctx context.Context, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var result Overview
	err := s.read(ctx, req.token, req.scope, func(tx *sql.Tx, _ identity.Scope) error {
		var err error
		result.Scope, err = readScope(ctx, tx, req.scope, req.key)
		if err != nil {
			return err
		}
		result.Scope.HistoryAvailable = s.history.source(req.scope, req.key) != ""
		values := scopeArgs(req)
		err = tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER (WHERE p.state='ready'),
			count(*) FILTER (WHERE p.state='unhealthy'),count(*) FILTER (WHERE p.state='pending'),
			count(*) FILTER (WHERE p.state='unknown'),count(*) FILTER (WHERE p.state='terminating'),
			count(*) FILTER (WHERE p.state='completed')`+podJoin, values...).
			Scan(&result.Total, &result.Ready, &result.Unhealthy, &result.Pending, &result.Unknown, &result.Terminating, &result.Completed)
		if err != nil {
			return err
		}
		var usage Usage
		var at sql.NullTime
		var cpu, memory sql.NullInt64
		err = tx.QueryRowContext(ctx, `SELECT max(m.sampled_at),sum(m.cpu_milli),sum(m.memory_bytes),count(*),count(DISTINCT m.pod_uid)
			FROM cmp_pod_monitor_usage m JOIN cmp_pod_monitor_scopes s USING (tenant_id,project_id,cluster_id,namespace)
			JOIN cmp_pod_monitor_pods p ON (p.tenant_id,p.project_id,p.cluster_id,p.namespace,p.generation,p.uid)=
			(s.tenant_id,s.project_id,s.cluster_id,s.namespace,s.published,m.pod_uid)
			WHERE `+scopeKey+` AND m.report_at=s.metrics_at AND m.sampled_at>=statement_timestamp()-interval '3 minutes'`, values...).
			Scan(&at, &cpu, &memory, &usage.Containers, &result.Measured)
		if err == nil && at.Valid && cpu.Valid && memory.Valid {
			usage.At, usage.CPU, usage.Memory = at.Time, cpu.Int64, memory.Int64
			result.Usage = &usage
		}
		return err
	})
	return result, err
}

func scopeArgs(req request) []any {
	return []any{req.scope.Tenant, req.scope.Project, req.key.Cluster, req.key.Namespace}
}

func readUsage(ctx context.Context, tx *sql.Tx, scope identity.Scope, key Key, items []Item, detail *Detail) (retErr error) {
	uids := make([]string, 0, len(items)+1)
	targets := make(map[string]*Item, len(items)+1)
	for i := range items {
		uids = append(uids, items[i].UID)
		targets[items[i].UID] = &items[i]
	}
	if detail != nil {
		uids = append(uids, detail.Pod.UID)
		targets[detail.Pod.UID] = &detail.Pod
	}
	if len(uids) == 0 {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT m.pod_uid,max(m.sampled_at),sum(m.cpu_milli),sum(m.memory_bytes),count(*)
		FROM cmp_pod_monitor_usage m JOIN cmp_pod_monitor_scopes s USING(tenant_id,project_id,cluster_id,namespace)
		WHERE `+scopeKey+` AND m.report_at=s.metrics_at AND m.pod_uid=ANY($5::text[])
		AND m.sampled_at>=statement_timestamp()-interval '3 minutes' GROUP BY m.pod_uid`,
		scope.Tenant, scope.Project, key.Cluster, key.Namespace, uids)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	for rows.Next() {
		var uid string
		var usage Usage
		if err := rows.Scan(&uid, &usage.At, &usage.CPU, &usage.Memory, &usage.Containers); err != nil {
			return err
		}
		targets[uid].Usage = &usage
	}
	return rows.Err()
}

func (s Store) series(ctx context.Context, r *http.Request, req request) (any, error) {
	values, err := filters(r, "window", "metric", "pod")
	if err != nil {
		return nil, err
	}
	window := values.Get("window")
	if window == "" {
		window = "15m"
	}
	seconds := map[string]int{"15m": 900, "1h": 3600, "24h": 86400, "7d": 604800}[window]
	if seconds == 0 {
		return nil, ErrInvalid
	}
	metric, uid := values.Get("metric"), values.Get("pod")
	if uid != "" && !provider.ValidWorkloadUID(uid) {
		return nil, ErrInvalid
	}
	if metric != "" {
		return s.prometheusSeries(ctx, req, uid, metric, seconds)
	}
	if uid != "" {
		return nil, ErrInvalid
	}

	step := max(60, ((seconds+240*60-1)/(240*60))*60)
	result := Series{Points: []Point{}, Step: step, Source: "kubernetes-metrics"}
	err = s.read(ctx, req.token, req.scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		if _, err := readScope(ctx, tx, req.scope, req.key); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT date_bin(make_interval(secs=>$6),bucket,'2000-01-01 UTC'::timestamptz),
			avg(cpu_milli)::bigint,avg(memory_bytes)::bigint,min(measured)
			FROM cmp_pod_monitor_rollups
			WHERE (tenant_id,project_id,cluster_id,namespace)=($1,$2,$3,$4)
			  AND bucket>=statement_timestamp()-make_interval(secs=>$5) AND measured>0
			GROUP BY 1 ORDER BY 1 LIMIT 241`, append(scopeArgs(req), seconds, step)...)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			var point Point
			if err := rows.Scan(&point.At, &point.CPU, &point.Memory, &point.Measured); err != nil {
				return err
			}
			result.Points = append(result.Points, point)
		}
		return rows.Err()
	})
	return result, err
}

func (s Store) prometheusSeries(ctx context.Context, req request, uid, metric string, seconds int) (Series, error) {
	if historyMetrics[metric] == "" {
		return Series{}, ErrInvalid
	}
	authorize := func() error {
		return s.read(ctx, req.token, req.scope, func(tx *sql.Tx, _ identity.Scope) error {
			if _, err := readScope(ctx, tx, req.scope, req.key); err != nil {
				return err
			}
			if uid != "" {
				_, err := scanPod(tx.QueryRowContext(ctx, `SELECT p.document,p.state`+podJoin+` AND p.uid=$5`, append(scopeArgs(req), uid)...))
				return err
			}
			return nil
		})
	}
	if err := authorize(); err != nil {
		return Series{}, err
	}
	source := s.history.source(req.scope, req.key)
	if source == "" {
		return Series{}, ErrHistoryUnavailable
	}
	result, err := s.history.read(ctx, req.scope.Tenant, source, req.key.Namespace, uid, metric, seconds)
	if err != nil {
		return Series{}, err
	}
	return result, authorize()
}
