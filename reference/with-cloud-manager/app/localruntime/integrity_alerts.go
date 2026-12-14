package localruntime

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
)

const IntegrityAlertsMigration = "0445_local_site_integrity_alerts"
const maxIntegritySources = 16

func MigrateIntegrityAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, IntegrityAlertsMigration)
}

type integrityObservation struct {
	Name       string    `json:"name"`
	ObservedAt time.Time `json:"observed_at"`
	Drifted    *bool     `json:"drifted"`
	Incomplete *bool     `json:"incomplete"`
}

type integrityObservationReceipt struct {
	Recorded bool `json:"recorded"`
}

func (s Store) recordSiteIntegrity(ctx context.Context, token string, scope identity.Scope, connector string, input integrityObservation) (integrityObservationReceipt, error) {
	now := time.Now()
	var receipt integrityObservationReceipt
	if !firewallScopeName.MatchString(input.Name) || input.Drifted == nil || input.Incomplete == nil ||
		input.ObservedAt.Before(now.Add(-2*time.Minute)) || input.ObservedAt.After(now.Add(15*time.Second)) {
		return receipt, ErrInvalid
	}
	err := s.withAgent(ctx, token, scope, connector, func(tx *sql.Tx, actor identity.Scope) error {
		var identityID string
		err := tx.QueryRowContext(ctx, `SELECT connector_id FROM cmp_local_connectors
			WHERE (tenant_id,project_id,connector_id)=($1,$2,$3) AND agent_id=$4 AND revoked_at IS NULL FOR UPDATE`,
			scope.Tenant, scope.Project, connector, actor.Principal).Scan(&identityID)
		if errors.Is(err, sql.ErrNoRows) {
			return identity.ErrForbidden
		}
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO cmp_local_integrity_observations AS previous
				(tenant_id,project_id,connector_id,name,observed_at)
			SELECT $1,$2,$3,$4,$5 WHERE EXISTS (SELECT FROM cmp_local_integrity_observations
				WHERE (tenant_id,project_id,connector_id,name)=($1,$2,$3,$4)) OR
				(SELECT count(*) FROM cmp_local_integrity_observations WHERE (tenant_id,project_id,connector_id)=($1,$2,$3))<$6
			ON CONFLICT (tenant_id,project_id,connector_id,name) DO UPDATE SET observed_at=EXCLUDED.observed_at
			WHERE previous.observed_at<EXCLUDED.observed_at`, scope.Tenant, scope.Project, connector, input.Name, input.ObservedAt, maxIntegritySources)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			var known bool
			err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM cmp_local_integrity_observations
				WHERE (tenant_id,project_id,connector_id,name)=($1,$2,$3,$4))`, scope.Tenant, scope.Project, connector, input.Name).Scan(&known)
			if err != nil {
				return err
			}
			if !known {
				return ErrInvalid
			}
			return nil
		}
		if err := applyIntegrityObservation(ctx, tx, scope, connector+"/"+input.Name, input); err != nil {
			return err
		}
		receipt.Recorded = true
		return nil
	})
	return receipt, err
}

func applyIntegrityObservation(ctx context.Context, tx *sql.Tx, scope identity.Scope, subject string, input integrityObservation) error {
	const ruleStates = `SELECT 'site_integrity_drift' AS rule, 'drifted' AS state, $4::boolean AS active, NOT $5::boolean AS can_resolve
		UNION ALL SELECT 'site_integrity_unverified', 'unverified', $5::boolean, true`
	_, err := tx.ExecContext(ctx, `WITH findings AS (`+ruleStates+`), resolved AS (
		UPDATE cmp_project_alerts a SET resolved_at=statement_timestamp(),resolution_reason='aligned',revision=a.revision+1
		FROM findings f WHERE (a.tenant_id,a.project_id,a.rule,a.subject_id)=($1,$2,f.rule,$3)
			AND a.resolved_at IS NULL AND NOT f.active AND f.can_resolve
	)
	INSERT INTO cmp_project_alerts(tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
	SELECT $1,$2,rule,$3,'site-integrity','','',state FROM findings WHERE active
	ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING`,
		scope.Tenant, scope.Project, subject, *input.Drifted, *input.Incomplete)
	return err
}

func EvaluateSiteIntegrityAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE cmp_project_alerts a SET resolved_at=statement_timestamp(),
			resolution_reason='monitoring_ended',revision=a.revision+1
		WHERE (a.tenant_id,a.project_id)=($1,$2) AND a.rule IN ('site_integrity_drift','site_integrity_unverified') AND a.resolved_at IS NULL
		AND EXISTS (SELECT FROM cmp_local_connectors c WHERE (c.tenant_id,c.project_id,c.connector_id)=
			(a.tenant_id,a.project_id,split_part(a.subject_id,'/',1)) AND c.revoked_at IS NOT NULL)`, tenant, project); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM cmp_local_integrity_observations obs
		WHERE (obs.tenant_id,obs.project_id)=($1,$2) AND obs.observed_at<statement_timestamp()-interval '1 day'
		AND NOT EXISTS (SELECT FROM cmp_project_alerts a WHERE (a.tenant_id,a.project_id,a.subject_id)=
			(obs.tenant_id,obs.project_id,obs.connector_id||'/'||obs.name)
			AND a.rule IN ('site_integrity_drift','site_integrity_unverified') AND a.resolved_at IS NULL)`, tenant, project)
	return err
}
