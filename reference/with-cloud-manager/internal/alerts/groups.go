package alerts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"slices"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
)

const NotificationGroupsMigration = "0395_alert_notification_groups"
const maxNotificationGroups = 64

var alertPolicyID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
var ErrGroupConflict = errors.New("alert notification group revision or quota conflict")

type NotificationGroup struct {
	ID        string    `json:"id"`
	Enabled   bool      `json:"enabled"`
	Rules     []string  `json:"rules"`
	Revision  int64     `json:"revision"`
	UpdatedAt time.Time `json:"updated_at"`
}

type NotificationGroupChange struct {
	After   *int64   `json:"after"`
	Enabled *bool    `json:"enabled"`
	Rules   []string `json:"rules"`
}

type NotificationGroups struct {
	Items []NotificationGroupSummary `json:"items"`
}

type NotificationGroupSummary struct {
	NotificationGroup
	ActiveReceivers int `json:"active_receivers"`
}

const alertGroupFields = `group_id,enabled,to_json(rules),revision,updated_at`

func ValidGroupID(id string) bool { return alertPolicyID.MatchString(id) }

func (change NotificationGroupChange) valid() bool {
	return change.After != nil && *change.After >= 0 && *change.After < math.MaxInt64 && change.Enabled != nil &&
		validNotificationRules(change.Rules)
}

func validNotificationRules(rules []string) bool {
	if len(rules) == 0 || len(rules) > 48 {
		return false
	}
	if len(rules) == 1 && rules[0] == "*" {
		return true
	}
	seen := make(map[string]bool, len(rules))
	for _, rule := range rules {
		if rule == "" || !validAlertRule(rule) || seen[rule] {
			return false
		}
		seen[rule] = true
	}
	return true
}

func scanGroup(row interface{ Scan(...any) error }, extra ...any) (NotificationGroup, error) {
	var item NotificationGroup
	var rules []byte
	fields := append([]any{&item.ID, &item.Enabled, &rules, &item.Revision, &item.UpdatedAt}, extra...)
	if err := row.Scan(fields...); err != nil {
		return item, err
	}
	err := json.Unmarshal(rules, &item.Rules)
	return item, err
}

func (s Store) NotificationGroups(ctx context.Context, token string, scope identity.Scope) (NotificationGroups, error) {
	result := NotificationGroups{Items: []NotificationGroupSummary{}}
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true}, func(tx *sql.Tx) (retErr error) {
		if _, _, err := authorize(ctx, tx, token, scope, identity.Manage); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT `+alertGroupFields+`, (SELECT count(*) FROM cmp_operation_event_sinks s
			WHERE (s.tenant_id,s.project_id,s.alert_group_id)=(g.tenant_id,g.project_id,g.group_id) AND s.enabled)
			FROM cmp_project_alert_groups g WHERE (tenant_id,project_id)=($1,$2) ORDER BY group_id LIMIT $3`,
			scope.Tenant, scope.Project, maxNotificationGroups)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			var group NotificationGroupSummary
			group.NotificationGroup, err = scanGroup(rows, &group.ActiveReceivers)
			if err != nil {
				return err
			}
			result.Items = append(result.Items, group)
		}
		return rows.Err()
	})
	return result, err
}

func (s Store) SaveNotificationGroup(ctx context.Context, token string, scope identity.Scope, id string, change NotificationGroupChange) (NotificationGroup, error) {
	var result NotificationGroup
	if !ValidGroupID(id) || !change.valid() {
		return result, ErrInvalid
	}
	rules := slices.Clone(change.Rules)
	slices.Sort(rules)
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		result, err = scanGroup(tx.QueryRowContext(ctx, `INSERT INTO cmp_project_alert_groups AS existing
			(tenant_id,project_id,group_id,enabled,rules)
			SELECT $1,$2,$3,$4,$5 WHERE
				($6::bigint=0 AND (SELECT count(*) FROM cmp_project_alert_groups WHERE (tenant_id,project_id)=($1,$2))<$7)
				OR EXISTS (SELECT FROM cmp_project_alert_groups WHERE (tenant_id,project_id,group_id,revision)=($1,$2,$3,$6))
			ON CONFLICT (tenant_id,project_id,group_id) DO UPDATE SET
				enabled=EXCLUDED.enabled,rules=EXCLUDED.rules,revision=existing.revision+1,updated_at=statement_timestamp()
			WHERE existing.revision=$6 RETURNING `+alertGroupFields, scope.Tenant, scope.Project, id, *change.Enabled, rules,
			*change.After, maxNotificationGroups))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrGroupConflict
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
			(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,outcome,revision,occurred_at)
			VALUES ($1,$2,'alert','notification_group_saved',$3,'alert-notification-group','',$4,'accepted',$5,clock_timestamp())`,
			actor.Tenant, actor.Project, id, actor.Principal, result.Revision)
		return err
	})
	return result, err
}

func MigrateNotificationGroups(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, NotificationGroupsMigration)
}
