package alerts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
)

const MaintenanceMigration = "0419_project_alert_maintenance"
const maxScheduledWindows = 64

var ErrWindowConflict = errors.New("alert maintenance window already exists, has ended, or exceeds project quota")

type MaintenanceWindow struct {
	ID          string     `json:"id"`
	Rules       []string   `json:"rules"`
	StartsAt    time.Time  `json:"starts_at"`
	EndsAt      time.Time  `json:"ends_at"`
	Status      string     `json:"status"`
	CancelledAt *time.Time `json:"cancelled_at,omitempty"`
}

type ScheduleMaintenance struct {
	ID       string    `json:"id"`
	Rules    []string  `json:"rules"`
	StartsAt time.Time `json:"starts_at"`
	EndsAt   time.Time `json:"ends_at"`
}

type MaintenanceWindows struct {
	Items []MaintenanceWindow `json:"items"`
}

const windowFields = `window_id,to_json(rules),starts_at,ends_at,cancelled_at,
	CASE WHEN cancelled_at IS NOT NULL THEN 'cancelled' WHEN ends_at<=statement_timestamp() THEN 'ended'
		WHEN starts_at>statement_timestamp() THEN 'scheduled' ELSE 'active' END`

func scanWindow(row interface{ Scan(...any) error }) (MaintenanceWindow, error) {
	var item MaintenanceWindow
	var rules []byte
	if err := row.Scan(&item.ID, &rules, &item.StartsAt, &item.EndsAt, &item.CancelledAt, &item.Status); err != nil {
		return item, err
	}
	err := json.Unmarshal(rules, &item.Rules)
	return item, err
}

func (s Store) MaintenanceWindows(ctx context.Context, token string, scope identity.Scope) (MaintenanceWindows, error) {
	result := MaintenanceWindows{Items: []MaintenanceWindow{}}
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true}, func(tx *sql.Tx) (retErr error) {
		if _, _, err := authorize(ctx, tx, token, scope, identity.Manage); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT `+windowFields+` FROM (
			(SELECT *, true AS is_current FROM cmp_project_alert_windows WHERE (tenant_id,project_id)=($1,$2)
				AND cancelled_at IS NULL AND ends_at>statement_timestamp() ORDER BY created_at DESC,window_id LIMIT $3)
			UNION ALL
			(SELECT *, false AS is_current FROM cmp_project_alert_windows WHERE (tenant_id,project_id)=($1,$2)
				AND (cancelled_at IS NOT NULL OR ends_at<=statement_timestamp()) ORDER BY created_at DESC,window_id LIMIT 32)
		) windows ORDER BY is_current DESC,created_at DESC,window_id`, scope.Tenant, scope.Project, maxScheduledWindows)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			item, err := scanWindow(rows)
			if err != nil {
				return err
			}
			result.Items = append(result.Items, item)
		}
		return rows.Err()
	})
	return result, err
}

func (s Store) ScheduleMaintenance(ctx context.Context, token string, scope identity.Scope, input ScheduleMaintenance) (MaintenanceWindow, error) {
	var item MaintenanceWindow
	input.StartsAt = input.StartsAt.UTC().Truncate(time.Microsecond)
	input.EndsAt = input.EndsAt.UTC().Truncate(time.Microsecond)
	if !alertPolicyID.MatchString(input.ID) || !validNotificationRules(input.Rules) || !input.EndsAt.After(input.StartsAt) ||
		input.EndsAt.Sub(input.StartsAt) > 7*24*time.Hour {
		return item, ErrInvalid
	}
	rules := slices.Clone(input.Rules)
	slices.Sort(rules)
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		var now time.Time
		if err := tx.QueryRowContext(ctx, `SELECT statement_timestamp()`).Scan(&now); err != nil {
			return err
		}
		if input.StartsAt.Before(now.Add(-5*time.Minute)) || input.StartsAt.After(now.Add(60*24*time.Hour)) || !input.EndsAt.After(now) {
			return ErrInvalid
		}
		item, err = scanWindow(tx.QueryRowContext(ctx, `INSERT INTO cmp_project_alert_windows
			(tenant_id,project_id,window_id,rules,starts_at,ends_at)
			SELECT $1,$2,$3,$4,$5,$6 WHERE (
				SELECT count(*) FROM cmp_project_alert_windows WHERE (tenant_id,project_id)=($1,$2)
				AND cancelled_at IS NULL AND ends_at>statement_timestamp())<$7
			ON CONFLICT DO NOTHING RETURNING `+windowFields, scope.Tenant, scope.Project,
			input.ID, rules, input.StartsAt, input.EndsAt, maxScheduledWindows))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrWindowConflict
		}
		if err != nil {
			return err
		}
		return recordMaintenance(ctx, tx, actor, input.ID, "maintenance_scheduled")
	})
	return item, err
}

func (s Store) CancelMaintenance(ctx context.Context, token string, scope identity.Scope, id string) (MaintenanceWindow, error) {
	var item MaintenanceWindow
	if !alertPolicyID.MatchString(id) {
		return item, ErrInvalid
	}
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		item, err = scanWindow(tx.QueryRowContext(ctx, `UPDATE cmp_project_alert_windows SET cancelled_at=statement_timestamp()
			WHERE (tenant_id,project_id,window_id)=($1,$2,$3) AND cancelled_at IS NULL AND ends_at>statement_timestamp()
			RETURNING `+windowFields, scope.Tenant, scope.Project, id))
		if errors.Is(err, sql.ErrNoRows) {
			item, err = scanWindow(tx.QueryRowContext(ctx, `SELECT `+windowFields+` FROM cmp_project_alert_windows
				WHERE (tenant_id,project_id,window_id)=($1,$2,$3) AND cancelled_at IS NOT NULL`, scope.Tenant, scope.Project, id))
			if errors.Is(err, sql.ErrNoRows) {
				return ErrWindowConflict
			}
			return err
		}
		if err != nil {
			return err
		}
		return recordMaintenance(ctx, tx, actor, id, "maintenance_cancelled")
	})
	return item, err
}

func recordMaintenance(ctx context.Context, tx *sql.Tx, actor identity.Scope, id, action string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,outcome,revision,occurred_at)
		VALUES ($1,$2,'alert',$3,$4,'alert-maintenance-window','',$5,'accepted',1,statement_timestamp())`,
		actor.Tenant, actor.Project, action, id, actor.Principal)
	return err
}

func ReleaseDeferred(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, `SELECT cmp_release_deferred_alerts($1,$2)`, tenant, project)
	return err
}

func MigrateMaintenance(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, MaintenanceMigration)
}
