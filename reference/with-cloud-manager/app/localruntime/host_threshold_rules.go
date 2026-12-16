package localruntime

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/migrations"
)

const HostThresholdAlertsMigration = "0433_local_host_threshold_alerts"
const HostDetailThresholdAlertsMigration = "0452_local_host_detail_threshold_alerts"
const HostPressureThresholdAlertsMigration = "0456_local_host_pressure_threshold_alerts"
const HostIOThresholdAlertsMigration = "0462_local_host_io_threshold_alerts"
const HostServiceRestartAlertsMigration = "0478_local_host_service_restart_alerts"
const HostServiceRestartEvidenceMigration = "0479_local_host_service_restart_evidence"
const hostThresholdRuleFields = `resource_id,metric,enabled,window_minutes,threshold,revision,updated_at`
const hostThresholdTable = "cmp_local_host_threshold_rules"
const hostDetailThresholdTable = "cmp_local_host_detail_threshold_rules"
const hostPressureThresholdTable = "cmp_local_host_pressure_threshold_rules"

type HostThresholdRule struct {
	Resource      string    `json:"resource"`
	Metric        string    `json:"metric"`
	Enabled       bool      `json:"enabled"`
	WindowMinutes int       `json:"window_minutes"`
	Threshold     int64     `json:"threshold"`
	Revision      int64     `json:"revision"`
	Updated       time.Time `json:"updated_at"`
}

type HostThresholdRuleInput struct {
	Resource      string `json:"resource"`
	After         *int64 `json:"after"`
	Enabled       *bool  `json:"enabled"`
	WindowMinutes int    `json:"window_minutes"`
	Threshold     int64  `json:"threshold"`
}

func hostThresholdSpec(metric string) (table string, max int64) {
	switch metric {
	case "cpu_milli":
		return hostThresholdTable, 100_000_000
	case "memory_mib":
		return hostThresholdTable, (1 << 33) - 1
	case "filesystem_bp":
		return hostThresholdTable, 10_000
	case "inode_bp", "swap_bp", "disk_busy_bp":
		return hostDetailThresholdTable, 10_000
	case "service_restart_increase":
		return hostDetailThresholdTable, math.MaxUint32
	case "disk_io_bps", "network_drops_ps", "network_errors_ps":
		return hostDetailThresholdTable, maxHostValue
	}
	if suffix, found := strings.CutPrefix(metric, "pressure_"); found {
		entity, series, _ := strings.Cut(suffix, "_")
		if _, valid := hostPressurePath(series, entity); valid {
			return hostPressureThresholdTable, 10_000
		}
	}
	return "", 0
}

func (input HostThresholdRuleInput) valid(max int64) bool {
	return validAssetID.MatchString(input.Resource) && input.After != nil && *input.After >= 0 &&
		*input.After < math.MaxInt64 && input.Enabled != nil && input.WindowMinutes >= 2 &&
		input.WindowMinutes <= 15 && input.Threshold >= 1 && input.Threshold <= max
}

func scanHostThresholdRule(row interface{ Scan(...any) error }) (HostThresholdRule, error) {
	var item HostThresholdRule
	err := row.Scan(&item.Resource, &item.Metric, &item.Enabled, &item.WindowMinutes, &item.Threshold, &item.Revision, &item.Updated)
	return item, err
}

func (s Store) hostThresholdRules(ctx context.Context, token string, scope identity.Scope, connector, table string) ([]HostThresholdRule, error) {
	items := []HostThresholdRule{}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		if _, err := readConnector(ctx, tx, scope, connector); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT `+hostThresholdRuleFields+` FROM `+table+
			operationScope+` ORDER BY metric`, scope.Tenant, scope.Project, connector)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			item, err := scanHostThresholdRule(rows)
			if err != nil {
				return err
			}
			items = append(items, item)
		}
		return rows.Err()
	})
	return items, err
}

func (s Store) setHostThresholdRule(ctx context.Context, token string, scope identity.Scope, connector, metric string, input HostThresholdRuleInput) (HostThresholdRule, error) {
	var result HostThresholdRule
	table, max := hostThresholdSpec(metric)
	if !input.valid(max) {
		return result, ErrInvalid
	}
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		var revoked bool
		err = tx.QueryRowContext(ctx, `SELECT revoked_at IS NOT NULL FROM cmp_local_connectors`+
			operationScope+` FOR UPDATE`, scope.Tenant, scope.Project, connector).Scan(&revoked)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMissing
		}
		if err != nil {
			return err
		}
		if revoked {
			return ErrConflict
		}
		var resource string
		err = tx.QueryRowContext(ctx, `SELECT resource_id FROM cmp_local_host_samples`+
			operationScope+` ORDER BY minute DESC LIMIT 1`, scope.Tenant, scope.Project, connector).Scan(&resource)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMissing
		}
		if err != nil {
			return err
		}
		if resource != input.Resource {
			return ErrConflict
		}
		result, err = scanHostThresholdRule(tx.QueryRowContext(ctx, `INSERT INTO `+table+` AS current
			(tenant_id,project_id,connector_id,resource_id,metric,enabled,window_minutes,threshold)
			SELECT $1,$2,$3,$4,$5,$6,$7,$8 WHERE $9::bigint=0 OR EXISTS (
				SELECT FROM `+table+operationScope+` AND metric=$5 AND revision=$9)
			ON CONFLICT (tenant_id,project_id,connector_id,metric) DO UPDATE SET resource_id=EXCLUDED.resource_id,
				enabled=EXCLUDED.enabled,window_minutes=EXCLUDED.window_minutes,threshold=EXCLUDED.threshold,
				revision=current.revision+1,updated_at=statement_timestamp()
			WHERE current.revision=$9 RETURNING `+hostThresholdRuleFields,
			scope.Tenant, scope.Project, connector, resource, metric, *input.Enabled, input.WindowMinutes, input.Threshold, *input.After))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
			(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,outcome,occurred_at)
			VALUES ($1,$2,'alert','linux_host_threshold_rule_saved',$3,'linux-host','',$4,'accepted',clock_timestamp())`,
			actor.Tenant, actor.Project, connector+"/"+resource+"/"+metric, actor.Principal)
		return err
	})
	return result, err
}

func MigrateHostThresholdAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, HostThresholdAlertsMigration)
}

func MigrateHostDetailThresholdAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, HostDetailThresholdAlertsMigration)
}

func MigrateHostPressureThresholdAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, HostPressureThresholdAlertsMigration)
}

func MigrateHostIOThresholdAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, HostIOThresholdAlertsMigration)
}

func MigrateHostServiceRestartAlerts(ctx context.Context, db *sql.DB) error {
	if err := dbschema.Apply(ctx, db, HostServiceRestartAlertsMigration); err != nil {
		return err
	}
	return dbschema.Apply(ctx, db, HostServiceRestartEvidenceMigration)
}

func EvaluateHostThresholdAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, migrations.LocalHostThresholdAlerts(), tenant, project)
	return err
}
