package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
)

func MigrateWebsiteCertificates(ctx context.Context, db *sql.DB) error {
	if err := dbschema.Apply(ctx, db, WebsiteCertificatesMigration); err != nil {
		return err
	}
	return dbschema.Apply(ctx, db, WebsiteCertificateHistoryMigration)
}

type certificateReportReceipt struct {
	Recorded bool `json:"recorded"`
}

func (s Store) recordWebsiteCertificates(ctx context.Context, token string, scope identity.Scope, connector string,
	input WebsiteCertificateReport,
) (certificateReportReceipt, error) {
	var result certificateReportReceipt
	if !input.valid(time.Now()) {
		return result, ErrInvalid
	}
	sites := input.Sites
	if sites == nil {
		sites = []delivery.GatewaySiteStatus{}
	}
	raw, err := json.Marshal(sites)
	if err != nil {
		return result, err
	}
	err = s.withAgent(ctx, token, scope, connector, func(tx *sql.Tx, _ identity.Scope) error {
		var locked string
		if err := tx.QueryRowContext(ctx, `SELECT connector_id FROM cmp_local_connectors
			WHERE (tenant_id,project_id,connector_id)=($1,$2,$3) AND revoked_at IS NULL FOR UPDATE`,
			scope.Tenant, scope.Project, connector).Scan(&locked); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return identity.ErrForbidden
			}
			return err
		}
		const statement = `INSERT INTO cmp_local_website_certificates AS current
			(tenant_id,project_id,connector_id,source,minimum_hours,last_attempt,checked_at,available,gateway,version,sites)
			SELECT $1,$2,$3,$4,$5,$6::timestamptz,CASE WHEN $7::boolean THEN $6 ELSE NULL END,$7,$8,$9,$10::jsonb
			WHERE EXISTS (SELECT FROM cmp_local_website_certificates
				WHERE (tenant_id,project_id,connector_id,source)=($1,$2,$3,$4)) OR
				(SELECT count(*) FROM cmp_local_website_certificates WHERE (tenant_id,project_id,connector_id)=($1,$2,$3))<$11
			ON CONFLICT (tenant_id,project_id,connector_id,source) DO UPDATE SET
				minimum_hours=EXCLUDED.minimum_hours,last_attempt=EXCLUDED.last_attempt,available=EXCLUDED.available,
				checked_at=COALESCE(EXCLUDED.checked_at,current.checked_at),
				gateway=CASE WHEN EXCLUDED.available THEN EXCLUDED.gateway ELSE current.gateway END,
				version=CASE WHEN EXCLUDED.available THEN EXCLUDED.version ELSE current.version END,
				sites=CASE WHEN EXCLUDED.available THEN EXCLUDED.sites ELSE current.sites END
			WHERE current.last_attempt<EXCLUDED.last_attempt RETURNING 1`
		var recorded int
		err := tx.QueryRowContext(ctx, statement, scope.Tenant, scope.Project, connector, input.Source, input.MinimumHours,
			input.ObservedAt, *input.Available, input.Gateway, input.Version, raw, maxCertificateSources).Scan(&recorded)
		if errors.Is(err, sql.ErrNoRows) {
			var exists bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM cmp_local_website_certificates
				WHERE (tenant_id,project_id,connector_id,source)=($1,$2,$3,$4))`, scope.Tenant, scope.Project, connector, input.Source).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return ErrConflict
			}
			return nil
		}
		result.Recorded = err == nil
		return err
	})
	return result, err
}

func (s Store) websiteCertificates(ctx context.Context, token string, scope identity.Scope, connector string) ([]WebsiteCertificateObservation, error) {
	result := []WebsiteCertificateObservation{}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		if _, err := readConnector(ctx, tx, scope, connector); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT s.source,s.minimum_hours,s.last_attempt,s.checked_at,s.gateway,s.version,s.sites,
			CASE WHEN c.revoked_at IS NOT NULL THEN 'ended'
				WHEN c.last_seen_at IS NULL OR c.last_seen_at<statement_timestamp()-interval '90 seconds'
					OR s.last_attempt<statement_timestamp()-interval '4 minutes' THEN 'stale'
				WHEN NOT s.available THEN 'unavailable' ELSE 'current' END
			FROM cmp_local_website_certificates s JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
			WHERE (s.tenant_id,s.project_id,s.connector_id)=($1,$2,$3) ORDER BY s.source`, scope.Tenant, scope.Project, connector)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			var observation WebsiteCertificateObservation
			var raw []byte
			if err := rows.Scan(&observation.Source, &observation.MinimumHours, &observation.LastAttempt,
				&observation.CheckedAt, &observation.Gateway, &observation.Version, &raw, &observation.State); err != nil {
				return err
			}
			if err := json.Unmarshal(raw, &observation.Sites); err != nil {
				return err
			}
			result = append(result, observation)
		}
		return rows.Err()
	})
	return result, err
}
