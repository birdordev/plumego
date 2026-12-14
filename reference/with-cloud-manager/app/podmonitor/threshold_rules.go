package podmonitor

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"net/http"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/migrations"
)

const ThresholdMigration = "0453_pod_namespace_threshold_alerts"
const thresholdRoute = NamespaceRoute + "/threshold-rules"
const thresholdFields = "condition,enabled,minimum_pods,duration_minutes,revision,updated_at"

type ThresholdRule struct {
	Condition       string    `json:"condition"`
	Enabled         bool      `json:"enabled"`
	MinimumPods     int       `json:"minimum_pods"`
	DurationMinutes int       `json:"duration_minutes"`
	Revision        int64     `json:"revision"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type thresholdInput struct {
	After           *int64 `json:"after"`
	Enabled         *bool  `json:"enabled"`
	MinimumPods     int    `json:"minimum_pods"`
	DurationMinutes int    `json:"duration_minutes"`
}

func (input thresholdInput) valid(condition string) bool {
	return (condition == "unhealthy" || condition == "pending") &&
		input.After != nil && *input.After >= 0 && *input.After < math.MaxInt64 && input.Enabled != nil &&
		input.MinimumPods >= 1 && input.MinimumPods <= provider.MaxMonitoredPods &&
		input.DurationMinutes >= 1 && input.DurationMinutes <= 60
}

func scanThreshold(row interface{ Scan(...any) error }) (ThresholdRule, error) {
	var rule ThresholdRule
	err := row.Scan(&rule.Condition, &rule.Enabled, &rule.MinimumPods, &rule.DurationMinutes, &rule.Revision, &rule.UpdatedAt)
	return rule, err
}

func (s Store) readThresholds(ctx context.Context, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return nil, ErrInvalid
	}
	items := []ThresholdRule{}
	err := s.read(ctx, req.token, req.scope, func(tx *sql.Tx, actor identity.Scope) (retErr error) {
		if _, err := readScope(ctx, tx, actor, req.key); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT `+thresholdFields+`
			FROM cmp_pod_namespace_threshold_rules s WHERE `+scopeKey+` ORDER BY condition`,
			actor.Tenant, actor.Project, req.key.Cluster, req.key.Namespace)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			rule, err := scanThreshold(rows)
			if err != nil {
				return err
			}
			items = append(items, rule)
		}
		return rows.Err()
	})
	return struct {
		Items []ThresholdRule `json:"items"`
	}{Items: items}, err
}

func (s Store) saveThresholdRule(ctx context.Context, req request, condition string, input thresholdInput) (ThresholdRule, error) {
	var rule ThresholdRule
	if !input.valid(condition) {
		return rule, ErrInvalid
	}
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, req.token, req.scope)
		if err != nil {
			return err
		}
		var revoked bool
		err = tx.QueryRowContext(ctx, `SELECT c.revoked_at IS NOT NULL`+scopeJoin+` WHERE `+scopeKey+` FOR UPDATE OF s,c`,
			actor.Tenant, actor.Project, req.key.Cluster, req.key.Namespace).Scan(&revoked)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMissing
		}
		if err != nil {
			return err
		}
		if revoked {
			return ErrConflict
		}
		rule, err = scanThreshold(tx.QueryRowContext(ctx, `INSERT INTO cmp_pod_namespace_threshold_rules AS current
			(tenant_id,project_id,cluster_id,namespace,condition,enabled,minimum_pods,duration_minutes)
			SELECT $1,$2,$3,$4,$5,$6,$7,$8 WHERE $9::bigint=0 OR EXISTS (
				SELECT FROM cmp_pod_namespace_threshold_rules s WHERE `+scopeKey+` AND condition=$5 AND revision=$9)
			ON CONFLICT (tenant_id,project_id,cluster_id,namespace,condition) DO UPDATE SET
				enabled=excluded.enabled,minimum_pods=excluded.minimum_pods,duration_minutes=excluded.duration_minutes,
				revision=current.revision+1,updated_at=statement_timestamp()
			WHERE current.revision=$9 RETURNING `+thresholdFields,
			actor.Tenant, actor.Project, req.key.Cluster, req.key.Namespace, condition, *input.Enabled,
			input.MinimumPods, input.DurationMinutes, *input.After))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
			(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,outcome,occurred_at)
			VALUES ($1,$2,'alert','pod_namespace_threshold_rule_saved',$3,'kubernetes-pod-namespace','',$4,'accepted',clock_timestamp())`,
			actor.Tenant, actor.Project, req.key.Cluster+"/"+req.key.Namespace+"/"+condition, actor.Principal)
		return err
	})
	return rule, err
}

func MigrateThresholds(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, ThresholdMigration)
}

func EvaluateThresholdAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, migrations.PodNamespaceThresholdAlerts(), tenant, project)
	return err
}
