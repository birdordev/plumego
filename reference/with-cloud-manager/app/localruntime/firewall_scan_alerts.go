package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
)

const FirewallScanAlertsMigration = "0401_local_firewall_scan_alerts"

func MigrateFirewallScanAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, FirewallScanAlertsMigration)
}

var firewallScopeName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,23}$`)

type FirewallScanObservation struct {
	SourceTags []string  `json:"source_tags,omitempty"`
	Scope      string    `json:"scope"`
	From       time.Time `json:"from"`
	Until      time.Time `json:"until"`
	Detected   *bool     `json:"detected"`
	Incomplete *bool     `json:"incomplete"`
}

type firewallScanReceipt struct {
	Recorded bool `json:"recorded"`
}

func (r FirewallScanObservation) valid(now time.Time) bool {
	window := r.Until.Sub(r.From)
	return r.Detected != nil && r.Incomplete != nil && validFirewallScanTags(r.SourceTags, *r.Detected) && firewallScopeName.MatchString(r.Scope) && window >= 30*time.Second && window <= time.Hour &&
		!r.Until.Before(now.Add(-90*time.Second)) && !r.Until.After(now.Add(15*time.Second))
}

func (s Store) recordFirewallScan(ctx context.Context, token string, scope identity.Scope, connector string,
	input FirewallScanObservation,
) (firewallScanReceipt, error) {
	var receipt firewallScanReceipt
	if !input.valid(time.Now()) {
		return receipt, ErrInvalid
	}
	tags, err := json.Marshal(append([]string{}, input.SourceTags...))
	if err != nil {
		return receipt, err
	}
	err = s.withAgent(ctx, token, scope, connector, func(tx *sql.Tx, _ identity.Scope) error {
		var bound string
		if err := tx.QueryRowContext(ctx, `SELECT connector_id FROM cmp_local_connectors
			WHERE (tenant_id,project_id,connector_id)=($1,$2,$3) AND revoked_at IS NULL FOR UPDATE`,
			scope.Tenant, scope.Project, connector).Scan(&bound); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return identity.ErrForbidden
			}
			return err
		}
		var through time.Time
		err := tx.QueryRowContext(ctx, `INSERT INTO cmp_local_firewall_scan_watermarks AS current
			(tenant_id,project_id,connector_id,scope,observed_through,source_tags)
			SELECT $1,$2,$3,$4,$5,$6::jsonb WHERE EXISTS (SELECT FROM cmp_local_firewall_scan_watermarks
				WHERE (tenant_id,project_id,connector_id,scope)=($1,$2,$3,$4)) OR
				(SELECT count(*) FROM cmp_local_firewall_scan_watermarks WHERE (tenant_id,project_id,connector_id)=($1,$2,$3)) < 8
			ON CONFLICT (tenant_id,project_id,connector_id,scope) DO UPDATE SET observed_through=EXCLUDED.observed_through,source_tags=EXCLUDED.source_tags
			WHERE current.observed_through<EXCLUDED.observed_through RETURNING observed_through`,
			scope.Tenant, scope.Project, connector, input.Scope, input.Until, string(tags)).Scan(&through)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		receipt.Recorded = true
		return updateFirewallScanAlert(ctx, tx, scope, connector+"/"+input.Scope, input)
	})
	return receipt, err
}

func updateFirewallScanAlert(ctx context.Context, tx *sql.Tx, scope identity.Scope, subject string, input FirewallScanObservation) error {
	if *input.Detected {
		_, err := tx.ExecContext(ctx, `INSERT INTO cmp_project_alerts
			(tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
			VALUES ($1,$2,'firewall_scan_detected',$3,'site-firewall','','','detected')
			ON CONFLICT (tenant_id,project_id,rule,subject_id) WHERE resolved_at IS NULL DO NOTHING`, scope.Tenant, scope.Project, subject)
		return err
	}
	if *input.Incomplete {
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE cmp_project_alerts SET resolved_at=statement_timestamp(),
		resolution_reason='aligned',revision=revision+1
		WHERE (tenant_id,project_id,rule,subject_id)=($1,$2,'firewall_scan_detected',$3) AND resolved_at IS NULL`,
		scope.Tenant, scope.Project, subject)
	return err
}

func EvaluateFirewallScanAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE cmp_project_alerts a SET resolved_at=statement_timestamp(),
		resolution_reason='monitoring_ended',revision=a.revision+1
		WHERE (a.tenant_id,a.project_id,a.rule)=($1,$2,'firewall_scan_detected') AND a.resolved_at IS NULL
		AND EXISTS (SELECT FROM cmp_local_connectors c WHERE (c.tenant_id,c.project_id,c.connector_id)=
			(a.tenant_id,a.project_id,split_part(a.subject_id,'/',1)) AND c.revoked_at IS NOT NULL)`, tenant, project); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE cmp_local_firewall_scan_watermarks SET source_tags='[]'
		WHERE (tenant_id,project_id)=($1,$2) AND observed_through<statement_timestamp()-interval '5 minutes' AND source_tags<>'[]'`, tenant, project); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM cmp_local_firewall_scan_watermarks
		WHERE (tenant_id,project_id)=($1,$2) AND observed_through<statement_timestamp()-interval '1 day'`, tenant, project)
	return err
}
