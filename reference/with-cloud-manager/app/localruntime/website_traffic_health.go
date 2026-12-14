package localruntime

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/migrations"
)

const WebsiteTrafficSourceHealthMigration = "0436_website_traffic_source_health"

type WebsiteTrafficHealthInput struct {
	At       time.Time `json:"at"`
	Format   string    `json:"format"`
	Readable *bool     `json:"readable"`
}

func (s Store) recordWebsiteTrafficHealth(ctx context.Context, token string, scope identity.Scope, connector, site string, input WebsiteTrafficHealthInput) (WebsiteTrafficSite, error) {
	var result WebsiteTrafficSite
	now := time.Now()
	at := input.At.Truncate(time.Microsecond)
	if !validLabel.MatchString(site) || !validTrafficFormat(input.Format) || input.Readable == nil ||
		at.Before(now.Add(-2*time.Minute)) || at.After(now.Add(30*time.Second)) {
		return result, ErrInvalid
	}
	err := s.withAgent(ctx, token, scope, connector, func(tx *sql.Tx, _ identity.Scope) error {
		if err := lockWebsiteTrafficConnector(ctx, tx, scope, connector); err != nil {
			return err
		}
		current, _, err := readWebsiteTrafficCheckpoint(ctx, tx, scope, connector, site)
		if err != nil {
			return err
		}
		if current.Format == "" {
			if err := registerWebsiteTraffic(ctx, tx, scope, connector, site, input.Format); err != nil {
				return err
			}
		}
		err = scanTrafficSite(tx.QueryRowContext(ctx, `UPDATE cmp_local_website_traffic_sources
			SET health_at=$5,unavailable_since=CASE WHEN $6::boolean THEN NULL ELSE COALESCE(unavailable_since,$5) END`+
			websiteTrafficScope+` AND format=$7 AND
			(health_at IS NULL OR health_at<$5 OR (health_at=$5 AND (unavailable_since IS NULL)=$6))
			RETURNING `+websiteTrafficSiteFields, scope.Tenant, scope.Project, connector, site, at, *input.Readable, input.Format), &result)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		return err
	})
	return result, err
}

func lockWebsiteTrafficConnector(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string) error {
	var revoked bool
	err := tx.QueryRowContext(ctx, `SELECT revoked_at IS NOT NULL FROM cmp_local_connectors`+
		operationScope+` FOR UPDATE`, scope.Tenant, scope.Project, connector).Scan(&revoked)
	if errors.Is(err, sql.ErrNoRows) || err == nil && revoked {
		return identity.ErrForbidden
	}
	return err
}

func MigrateWebsiteTrafficSourceHealth(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, WebsiteTrafficSourceHealthMigration)
}

func EvaluateWebsiteTrafficSourceAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, migrations.WebsiteTrafficSourceAlerts(), tenant, project, int64(connectorHeartbeatTimeout/time.Second))
	return err
}
