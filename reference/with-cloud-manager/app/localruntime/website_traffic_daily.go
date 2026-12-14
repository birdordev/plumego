package localruntime

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/internal/dbschema"
)

const WebsiteTrafficDailyMigration = "0437_website_traffic_daily"
const WebsiteGatewayBlocksMigration = "0446_local_website_gateway_blocks"
const websiteTrafficDailyRetention = 90

func MigrateWebsiteTrafficDaily(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, WebsiteTrafficDailyMigration)
}

func MigrateWebsiteGatewayBlocks(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, WebsiteGatewayBlocksMigration)
}

func websiteTrafficWindow(window string) (span time.Duration, step, days int) {
	switch window {
	case "30d":
		days = 30
	case "90d":
		days = websiteTrafficDailyRetention
	default:
		span, step = hostHistoryWindow(window)
		return span, step, 0
	}
	return time.Duration(days) * 24 * time.Hour, int((24 * time.Hour).Seconds()), days
}

func PruneWebsiteTrafficDays(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, `WITH expired AS (
		SELECT tenant_id,project_id,connector_id,site_id,day,route FROM cmp_local_website_traffic_days
		WHERE (tenant_id,project_id)=($1,$2)
			AND day<(statement_timestamp() AT TIME ZONE 'UTC')::date-($3::integer-1)
		ORDER BY day LIMIT 2000
	)
	DELETE FROM cmp_local_website_traffic_days d USING expired e
	WHERE (d.tenant_id,d.project_id,d.connector_id,d.site_id,d.day,d.route)=(e.tenant_id,e.project_id,e.connector_id,e.site_id,e.day,e.route)`,
		tenant, project, websiteTrafficDailyRetention)
	if err != nil {
		return err
	}
	return pruneWebsiteGatewayRules(ctx, tx, tenant, project)
}
