package localruntime

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/migrations"
)

const websiteTrafficScope = operationScope + ` AND site_id=$4`

func readWebsiteTrafficCheckpoint(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector, site string) (WebsiteTrafficCheckpoint, []byte, error) {
	var result WebsiteTrafficCheckpoint
	var data, digest []byte
	err := tx.QueryRowContext(ctx, `SELECT revision,format,cursor,report_hash FROM cmp_local_website_traffic_sources`+
		websiteTrafficScope, scope.Tenant, scope.Project, connector, site).
		Scan(&result.Revision, &result.Format, &data, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return result, nil, nil
	}
	if err != nil {
		return WebsiteTrafficCheckpoint{}, nil, err
	}
	if err := json.Unmarshal(data, &result.Cursor); err != nil {
		return WebsiteTrafficCheckpoint{}, nil, err
	}
	return result, digest, nil
}

func (s Store) WebsiteTrafficCheckpoint(ctx context.Context, token string, scope identity.Scope, connector, site string) (WebsiteTrafficCheckpoint, error) {
	var result WebsiteTrafficCheckpoint
	if !validLabel.MatchString(site) {
		return result, ErrInvalid
	}
	err := s.withAgent(ctx, token, scope, connector, func(tx *sql.Tx, _ identity.Scope) error {
		var err error
		result, _, err = readWebsiteTrafficCheckpoint(ctx, tx, scope, connector, site)
		return err
	})
	return result, err
}

func (s Store) RecordWebsiteTraffic(ctx context.Context, token string, scope identity.Scope, connector, site string, batch WebsiteTrafficBatch) (WebsiteTrafficCheckpoint, error) {
	var result WebsiteTrafficCheckpoint
	if !validLabel.MatchString(site) || !batch.valid(time.Now()) {
		return result, ErrInvalid
	}
	raw, err := json.Marshal(batch)
	if err != nil {
		return result, err
	}
	digest := sha256.Sum256(raw)
	err = s.withAgent(ctx, token, scope, connector, func(tx *sql.Tx, _ identity.Scope) error {
		if err := lockWebsiteTrafficConnector(ctx, tx, scope, connector); err != nil {
			return err
		}
		current, previous, err := readWebsiteTrafficCheckpoint(ctx, tx, scope, connector, site)
		if err != nil {
			return err
		}
		var storedDigest [sha256.Size]byte
		copy(storedDigest[:], previous)
		if current.Revision > 0 && batch.After == current.Revision-1 && digest == storedDigest {
			result = current
			return nil
		}
		if current.Revision == math.MaxInt64 || current.Revision != batch.After ||
			(current.Format != "" && current.Format != batch.Format) || current.Cursor == batch.Cursor ||
			(!batch.Gap && current.Cursor.File == batch.Cursor.File && batch.Cursor.Offset <= current.Cursor.Offset) {
			return ErrConflict
		}
		if current.Format == "" {
			if err := registerWebsiteTraffic(ctx, tx, scope, connector, site, batch.Format); err != nil {
				return err
			}
		}
		buckets, err := json.Marshal(batch.Buckets)
		if err != nil {
			return err
		}
		if len(batch.Buckets) > 0 {
			if err := rememberWebsiteTrafficRoutes(ctx, tx, scope, connector, site, batch.Buckets); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, migrations.LocalWebsiteTrafficApply(), scope.Tenant, scope.Project,
				connector, site, buckets); err != nil {
				return err
			}
		}
		if err := applyWebsiteGatewayRules(ctx, tx, scope, connector, site, batch.RuleBlocks); err != nil {
			return err
		}
		cursor, err := json.Marshal(batch.Cursor)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE cmp_local_website_traffic_sources SET
			revision=revision+1,cursor=$5::jsonb,report_hash=$6,last_seen_at=statement_timestamp(),
			gaps=gaps+CASE WHEN $7::boolean THEN 1 ELSE 0 END,dropped=dropped+$8`+
			websiteTrafficScope, scope.Tenant, scope.Project, connector, site, cursor, digest[:], batch.Gap, batch.Dropped)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM cmp_local_website_traffic_minutes`+websiteTrafficScope+
			` AND minute<statement_timestamp()-INTERVAL '7 days'`, scope.Tenant, scope.Project, connector, site)
		if err == nil {
			result = WebsiteTrafficCheckpoint{Revision: current.Revision + 1, Format: batch.Format, Cursor: batch.Cursor}
		}
		return err
	})
	return result, err
}

func rememberWebsiteTrafficRoutes(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector, site string, buckets []WebsiteTrafficBucket) error {
	routes := make([]string, 0, min(len(buckets), 32))
	for _, bucket := range buckets {
		if !slices.Contains(routes, bucket.Route) {
			routes = append(routes, bucket.Route)
		}
		if len(routes) > 32 {
			return ErrInvalid
		}
	}
	result, err := tx.ExecContext(ctx, `WITH merged AS (
		SELECT ARRAY(SELECT DISTINCT unnest(routes || $5::text[]) ORDER BY 1) AS labels
		FROM cmp_local_website_traffic_sources`+websiteTrafficScope+`
	) UPDATE cmp_local_website_traffic_sources SET routes=merged.labels FROM merged
	 WHERE (tenant_id,project_id,connector_id,site_id)=($1,$2,$3,$4)
	   AND cardinality(merged.labels)<=32`, scope.Tenant, scope.Project, connector, site, routes)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil {
		return err
	} else if count != 1 {
		return ErrConflict
	}
	return nil
}

func registerWebsiteTraffic(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector, site, format string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM cmp_local_website_traffic_sources`+operationScope+
		` AND GREATEST(last_seen_at,health_at)<statement_timestamp()-INTERVAL '7 days'`, scope.Tenant, scope.Project, connector); err != nil {
		return err
	}
	insert, err := tx.ExecContext(ctx, `INSERT INTO cmp_local_website_traffic_sources
		(tenant_id,project_id,connector_id,site_id,format,revision,cursor,last_seen_at)
		SELECT $1,$2,$3,$4,$5,0,'{}'::jsonb,statement_timestamp()
		WHERE $6 > (SELECT COUNT(*) FROM cmp_local_website_traffic_sources`+operationScope+`)`,
		scope.Tenant, scope.Project, connector, site, format, maxTrafficSites)
	if err != nil {
		return err
	}
	if n, err := insert.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrConflict
	}
	return nil
}
