package localruntime

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/migrations"
)

const WebsiteTrafficAlertsMigration = "0394_local_website_traffic_alerts"
const trafficRuleFields = `metric,enabled,window_minutes,minimum_requests,threshold_bp,revision,updated_at`

type WebsiteTrafficRule struct {
	Metric          string    `json:"metric"`
	Enabled         bool      `json:"enabled"`
	WindowMinutes   int       `json:"window_minutes"`
	MinimumRequests int       `json:"minimum_requests"`
	ThresholdBP     int       `json:"threshold_bp"`
	Revision        int64     `json:"revision"`
	Updated         time.Time `json:"updated_at"`
}

type WebsiteTrafficRuleInput struct {
	After           *int64 `json:"after"`
	Enabled         *bool  `json:"enabled"`
	WindowMinutes   int    `json:"window_minutes"`
	MinimumRequests int    `json:"minimum_requests"`
	ThresholdBP     int    `json:"threshold_bp"`
}

func validWebsiteTrafficMetric(metric string) bool {
	switch metric {
	case "client_error_rate", "server_error_rate", "slow_request_rate":
		return true
	default:
		return false
	}
}

func (input WebsiteTrafficRuleInput) valid() bool {
	return input.After != nil && *input.After >= 0 && *input.After < math.MaxInt64 && input.Enabled != nil &&
		input.WindowMinutes >= 5 && input.WindowMinutes <= 60 && input.MinimumRequests >= 1 && input.MinimumRequests <= 1_000_000 &&
		input.ThresholdBP >= 1 && input.ThresholdBP <= 10_000
}

func scanWebsiteTrafficRule(row interface{ Scan(...any) error }) (WebsiteTrafficRule, error) {
	var item WebsiteTrafficRule
	err := row.Scan(&item.Metric, &item.Enabled, &item.WindowMinutes, &item.MinimumRequests, &item.ThresholdBP, &item.Revision, &item.Updated)
	return item, err
}

func (s Store) WebsiteTrafficRules(ctx context.Context, token string, scope identity.Scope, connector, site string) ([]WebsiteTrafficRule, error) {
	items := []WebsiteTrafficRule{}
	if !validLabel.MatchString(site) {
		return nil, ErrInvalid
	}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		if err := ensureWebsiteTrafficSource(ctx, tx, scope, connector, site, false); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT `+trafficRuleFields+` FROM cmp_local_website_traffic_rules`+
			websiteTrafficScope+` ORDER BY metric`, scope.Tenant, scope.Project, connector, site)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			item, err := scanWebsiteTrafficRule(rows)
			if err != nil {
				return err
			}
			items = append(items, item)
		}
		return rows.Err()
	})
	return items, err
}

func (s Store) SetWebsiteTrafficRule(ctx context.Context, token string, scope identity.Scope, connector, site, metric string, input WebsiteTrafficRuleInput) (WebsiteTrafficRule, error) {
	var result WebsiteTrafficRule
	if !validLabel.MatchString(site) || !validWebsiteTrafficMetric(metric) || !input.valid() {
		return result, ErrInvalid
	}
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		if err := ensureWebsiteTrafficSource(ctx, tx, scope, connector, site, true); err != nil {
			return err
		}
		result, err = scanWebsiteTrafficRule(tx.QueryRowContext(ctx, `INSERT INTO cmp_local_website_traffic_rules AS current
			(tenant_id,project_id,connector_id,site_id,metric,enabled,window_minutes,minimum_requests,threshold_bp)
			SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9 WHERE $10::bigint=0 OR EXISTS (
				SELECT FROM cmp_local_website_traffic_rules`+websiteTrafficScope+` AND metric=$5 AND revision=$10)
			ON CONFLICT (tenant_id,project_id,connector_id,site_id,metric) DO UPDATE SET
				enabled=EXCLUDED.enabled,window_minutes=EXCLUDED.window_minutes,minimum_requests=EXCLUDED.minimum_requests,
				threshold_bp=EXCLUDED.threshold_bp,revision=current.revision+1,updated_at=statement_timestamp()
			WHERE current.revision=$10 RETURNING `+trafficRuleFields, scope.Tenant, scope.Project,
			connector, site, metric, *input.Enabled, input.WindowMinutes, input.MinimumRequests, input.ThresholdBP, *input.After))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
			(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,outcome,occurred_at)
			VALUES ($1,$2,'alert','website_traffic_rule_saved',$3,'website-traffic','',$4,'accepted',clock_timestamp())`,
			actor.Tenant, actor.Project, connector+"/"+site+"/"+metric, actor.Principal)
		return err
	})
	return result, err
}

func ensureWebsiteTrafficSource(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector, site string, writable bool) error {
	var revoked bool
	err := tx.QueryRowContext(ctx, `SELECT c.revoked_at IS NOT NULL FROM cmp_local_website_traffic_sources s
		JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
		WHERE (s.tenant_id,s.project_id,s.connector_id,s.site_id)=($1,$2,$3,$4)`,
		scope.Tenant, scope.Project, connector, site).Scan(&revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrMissing
	}
	if err == nil && writable && revoked {
		return ErrConflict
	}
	return err
}

func MigrateWebsiteTrafficAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, WebsiteTrafficAlertsMigration)
}

func EvaluateWebsiteTrafficAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, migrations.LocalWebsiteTrafficAlerts(), tenant, project)
	return err
}
