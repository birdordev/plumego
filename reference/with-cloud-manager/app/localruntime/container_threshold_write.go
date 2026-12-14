package localruntime

import (
	"context"
	"database/sql"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"
)

func (s Store) saveContainerThreshold(ctx context.Context, token string, key containerScope, group string, revision int64, input containerThresholdInput) (ContainerThresholdRule, error) {
	var result ContainerThresholdRule
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := lockContainerThresholdSource(ctx, tx, token, key)
		if err != nil {
			return err
		}
		result, err = scanContainerThreshold(tx.QueryRowContext(ctx, `INSERT INTO `+containerThresholdTable+` AS current
			(tenant_id,project_id,connector_id,engine,group_key,enabled,minimum_containers,duration_minutes)
			SELECT $1,$2,$3,$4,$5,$6,$7,$8 WHERE ($9::bigint=0 AND
				(SELECT count(*) FROM `+containerThresholdTable+` s WHERE `+containerKey+`)<$10)
			OR EXISTS (SELECT FROM `+containerThresholdTable+` s WHERE `+containerKey+` AND group_key=$5 AND revision=$9)
			ON CONFLICT (tenant_id,project_id,connector_id,engine,group_key) DO UPDATE SET
				enabled=excluded.enabled,minimum_containers=excluded.minimum_containers,duration_minutes=excluded.duration_minutes,
				revision=excluded.revision,updated_at=statement_timestamp()
			WHERE current.revision=$9 RETURNING `+containerThresholdFields,
			append(key.args(), group, *input.Enabled, input.MinimumContainers, input.DurationMinutes, revision, maxContainerThresholdGroups)...))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		return auditContainerThreshold(ctx, tx, actor, key, group, "container_group_threshold_rule_saved")
	})
	return result, err
}

func (s Store) deleteContainerThreshold(ctx context.Context, token string, key containerScope, group string, revision int64) error {
	return dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := lockContainerThresholdSource(ctx, tx, token, key)
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM `+containerThresholdTable+` s WHERE `+containerKey+` AND group_key=$5 AND revision=$6`,
			append(key.args(), group, revision)...)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count != 1 {
			return ErrConflict
		}
		_, err = tx.ExecContext(ctx, `UPDATE cmp_project_alerts SET
			resolved_at=GREATEST(statement_timestamp(),opened_at,acknowledged_at),resolution_reason='monitoring_ended',revision=revision+1
			WHERE (tenant_id,project_id,rule,subject_id)=($1,$2,$3,$4) AND resolved_at IS NULL`,
			key.Tenant, key.Project, containerThresholdRule, key.connector+"/"+key.engine+"/"+group)
		if err != nil {
			return err
		}
		return auditContainerThreshold(ctx, tx, actor, key, group, "container_group_threshold_rule_deleted")
	})
}
