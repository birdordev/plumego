package localruntime

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
)

const containerKey = `(s.tenant_id,s.project_id,s.connector_id,s.engine)=($1,$2,$3,$4)`
const containerSourceJoin = ` FROM cmp_container_monitor_sources s JOIN cmp_local_connectors c USING(tenant_id,project_id,connector_id) `
const containerSourceFields = `s.connector_id,s.engine,s.colima,s.runtime,s.runtime_namespace,s.observed_at,
	CASE WHEN c.revoked_at IS NOT NULL THEN 'revoked'
	     WHEN s.last_attempt<statement_timestamp()-interval '90 seconds' THEN 'stale'
	     WHEN s.unavailable THEN 'unavailable' ELSE 'current' END,
	(c.revoked_at IS NULL AND s.log_available AND NOT s.unavailable AND s.last_attempt>=statement_timestamp()-interval '90 seconds')`

type containerScope struct {
	identity.Scope
	connector, engine string
}

func (k containerScope) args() []any { return []any{k.Tenant, k.Project, k.connector, k.engine} }

func lockContainerAgent(ctx context.Context, tx *sql.Tx, token string, key containerScope) error {
	if token == "" {
		return identity.ErrUnauthenticated
	}
	actor, err := identity.LockProjectPermission(ctx, tx, token, key.Scope, identity.View)
	if err != nil {
		return err
	}
	member, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.View)
	if err != nil {
		return err
	}
	if member.Role != "viewer" {
		return identity.ErrForbidden
	}
	var id string
	err = tx.QueryRowContext(ctx, `SELECT connector_id FROM cmp_local_connectors`+scopeCondition+
		` AND connector_id=$3 AND agent_id=$4 AND revoked_at IS NULL FOR UPDATE`,
		key.Tenant, key.Project, key.connector, actor.Principal).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrForbidden
	}
	return err
}

func (s Store) publishContainers(ctx context.Context, token string, key containerScope, report ContainerReport) (ContainerSource, error) {
	var source ContainerSource
	if !report.valid(time.Now()) {
		return source, ErrInvalid
	}
	report.At = report.At.UTC().Truncate(time.Microsecond)
	data, err := json.Marshal(report)
	if err != nil || len(data) > maxContainerReport {
		return source, ErrInvalid
	}
	hash := sha256.Sum256(data)
	err = dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		if err := lockContainerAgent(ctx, tx, token, key); err != nil {
			return err
		}
		if err := saveContainerReport(ctx, tx, key, report, hash[:]); err != nil {
			return err
		}
		var err error
		source, _, err = readContainerSnapshot(ctx, tx, key)
		return err
	})
	return source, err
}

func saveContainerReport(ctx context.Context, tx *sql.Tx, key containerScope, report ContainerReport, hash []byte) error {
	args := key.args()
	var previousAt time.Time
	var fingerprint, profile string
	var runtime, namespace string
	reportedRuntime := report.Runtime
	if reportedRuntime == "" {
		reportedRuntime = "docker"
	}
	var previous, previousHash, unhealthy []byte
	var unavailable bool
	err := tx.QueryRowContext(ctx, `SELECT s.last_attempt,s.identity_digest,s.colima,s.runtime,s.runtime_namespace,s.report_digest,s.containers,s.unhealthy_since,s.unavailable
		FROM cmp_container_monitor_sources s WHERE `+containerKey, args...).
		Scan(&previousAt, &fingerprint, &profile, &runtime, &namespace, &previousHash, &previous, &unhealthy, &unavailable)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM cmp_container_monitor_sources
			WHERE (tenant_id,project_id,connector_id)=($1,$2,$3)`, args[:3]...).Scan(&count); err != nil {
			return err
		}
		if count >= 8 {
			return ErrConflict
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO cmp_container_monitor_sources
			(tenant_id,project_id,connector_id,engine,identity_digest,colima,last_attempt,unavailable,log_available,report_digest,runtime,runtime_namespace)
			VALUES ($1,$2,$3,$4,$5,$6,$7,true,false,$8,$9,$10)`, append(args, report.Identity, report.Colima, report.At, hash, reportedRuntime, report.Namespace)...)
		if err != nil {
			return err
		}
	case err != nil:
		return err
	case fingerprint != report.Identity || profile != report.Colima || runtime != reportedRuntime || namespace != report.Namespace || report.At.Before(previousAt):
		return ErrConflict
	case report.At.Equal(previousAt):
		if slices.Equal(hash, previousHash) {
			return nil
		}
		return ErrConflict
	}
	if report.Containers == nil {
		_, err := tx.ExecContext(ctx, `UPDATE cmp_container_monitor_sources s SET last_attempt=$5,report_digest=$6,
			unavailable_since=CASE WHEN s.unavailable THEN COALESCE(s.unavailable_since,s.last_attempt) ELSE $5 END,
			unavailable=true,log_available=false WHERE `+containerKey, append(args, report.At, hash)...)
		return err
	}
	raw, err := json.Marshal(*report.Containers)
	if err != nil {
		return err
	}
	if unavailable || report.At.Sub(previousAt) > 90*time.Second {
		unhealthy = nil
	}
	since, err := containerUnhealthySince(unhealthy, *report.Containers, report.At)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE cmp_container_monitor_sources s SET last_attempt=$5,report_digest=$6,
		observed_at=$5,unavailable=false,unavailable_since=NULL,log_available=$7,containers=$8,unhealthy_since=$9 WHERE `+containerKey,
		append(args, report.At, hash, report.Logs, string(raw), since)...)
	if err != nil {
		return err
	}
	if err := saveContainerSamples(ctx, tx, key, raw); err != nil {
		return err
	}
	return saveContainerEvents(ctx, tx, key, report.At, previous, *report.Containers)
}

func saveContainerSamples(ctx context.Context, tx *sql.Tx, key containerScope, raw []byte) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_container_monitor_samples
		(tenant_id,project_id,connector_id,engine,bucket,container_id,compose_project,at,cpu_milli,memory_bytes,rx_bytes,tx_bytes)
		SELECT $1,$2,$3,$4,date_trunc('minute',x.at),c.id,COALESCE(c.compose_project,''),x.at,
			x.cpu_milli,x.memory_bytes,x.rx_bytes_per_second,x.tx_bytes_per_second
		FROM jsonb_to_recordset($5::jsonb) AS c(id text,compose_project text,usage jsonb)
		CROSS JOIN LATERAL jsonb_to_record(c.usage) AS x(at timestamptz,cpu_milli bigint,memory_bytes bigint,
			rx_bytes_per_second bigint,tx_bytes_per_second bigint)
		WHERE x.at IS NOT NULL
		ON CONFLICT (tenant_id,project_id,connector_id,engine,bucket,container_id) DO UPDATE SET
			at=excluded.at,cpu_milli=excluded.cpu_milli,memory_bytes=excluded.memory_bytes,
			rx_bytes=excluded.rx_bytes,tx_bytes=excluded.tx_bytes
		WHERE excluded.at>=cmp_container_monitor_samples.at`, append(key.args(), string(raw))...)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM cmp_container_monitor_samples s WHERE `+containerKey+
		` AND s.bucket<statement_timestamp()-interval '7 days'`, key.args()...)
	return err
}
