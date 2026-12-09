package localruntime

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

const ContainerDiagnosticsMigration = "0385_container_diagnostics"
const containerLogColumns = `id,container_id,started_at,lines,status,expires_at,result`

type ContainerLog struct {
	ID        string                    `json:"id"`
	UID       string                    `json:"uid"`
	Started   time.Time                 `json:"started_at"`
	Lines     int                       `json:"lines"`
	Status    string                    `json:"status"`
	ExpiresAt time.Time                 `json:"expires_at"`
	Result    []provider.DiagnosticLine `json:"result,omitempty"`
}

type containerLogClaim struct {
	Work  *ContainerLog `json:"work,omitempty"`
	Lease string        `json:"lease,omitempty"`
}

type ContainerLogReceipt struct {
	Lease  string                    `json:"lease"`
	Status string                    `json:"status"`
	Lines  []provider.DiagnosticLine `json:"lines,omitempty"`
}

func scanContainerLog(row interface{ Scan(...any) error }) (ContainerLog, error) {
	var record ContainerLog
	var raw []byte
	err := row.Scan(&record.ID, &record.UID, &record.Started, &record.Lines, &record.Status, &record.ExpiresAt, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return record, ErrMissing
	}
	if err == nil && raw != nil {
		err = json.Unmarshal(raw, &record.Result)
	}
	return record, err
}

func auditContainerLog(ctx context.Context, tx *sql.Tx, actor identity.Scope, key containerScope, uid, id, action string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,outcome,occurred_at)
		SELECT $1,$2,'project_access',$5,$6,s.runtime||'-container','',$7,'accepted',clock_timestamp()
		FROM cmp_container_monitor_sources s WHERE `+containerKey, append(key.args(), action, key.connector+"/"+key.engine+"/"+uid+"/"+id, actor.Principal)...)
	return err
}

func (s Store) requestContainerLog(ctx context.Context, token string, key containerScope, uid string, lines int) (ContainerLog, error) {
	var record ContainerLog
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, key.Scope)
		if err != nil {
			return err
		}
		source, items, err := readContainerSnapshot(ctx, tx, key)
		if err != nil {
			return err
		}
		if !source.Logs {
			return ErrConflict
		}
		var started *time.Time
		for _, item := range items {
			if item.ID == uid {
				started = item.Started
				break
			}
		}
		if started == nil {
			return ErrMissing
		}
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM cmp_container_monitor_logs s WHERE `+containerKey+
			` AND expires_at>statement_timestamp()`, key.args()...).Scan(&count); err != nil {
			return err
		}
		if count >= 16 {
			return ErrConflict
		}
		record, err = scanContainerLog(tx.QueryRowContext(ctx, `INSERT INTO cmp_container_monitor_logs
			(tenant_id,project_id,connector_id,engine,id,container_id,started_at,requester,lines,status,expires_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'pending',statement_timestamp()+interval '5 minutes')
			RETURNING `+containerLogColumns, append(key.args(), rand.Text(), uid, *started, actor.Principal, lines)...))
		if err != nil {
			return err
		}
		return auditContainerLog(ctx, tx, actor, key, uid, record.ID, "container_log_requested")
	})
	return record, err
}

func (s Store) getContainerLog(ctx context.Context, token string, key containerScope, uid, id string) (ContainerLog, error) {
	var result ContainerLog
	err := s.read(ctx, token, key.Scope, func(tx *sql.Tx, actor identity.Scope) error {
		if _, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Manage); err != nil {
			return err
		}
		var err error
		result, err = scanContainerLog(tx.QueryRowContext(ctx, `SELECT `+containerLogColumns+` FROM cmp_container_monitor_logs s WHERE `+containerKey+
			` AND id=$5 AND container_id=$6 AND requester=$7 AND expires_at>statement_timestamp()`, append(key.args(), id, uid, actor.Principal)...))
		return err
	})
	return result, err
}

func (s Store) claimContainerLog(ctx context.Context, token string, key containerScope) (containerLogClaim, error) {
	queue := containerLogClaim{}
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		if err := lockContainerAgent(ctx, tx, token, key); err != nil {
			return err
		}
		var enabled bool
		err := tx.QueryRowContext(ctx, `SELECT s.log_available AND NOT s.unavailable AND s.last_attempt>=statement_timestamp()-interval '90 seconds'
			FROM cmp_container_monitor_sources s WHERE `+containerKey, key.args()...).Scan(&enabled)
		if errors.Is(err, sql.ErrNoRows) || err == nil && !enabled {
			return nil
		}
		if err != nil {
			return err
		}
		lease := rand.Text()
		record, err := scanContainerLog(tx.QueryRowContext(ctx, `UPDATE cmp_container_monitor_logs s SET
			status='claimed',lease=$5,lease_until=statement_timestamp()+interval '25 seconds' WHERE `+containerKey+
			` AND id=(SELECT id FROM cmp_container_monitor_logs s WHERE `+containerKey+`
				AND expires_at>statement_timestamp()
				AND (status='pending' OR status='claimed' AND lease_until<=statement_timestamp()) ORDER BY expires_at,id LIMIT 1)
			RETURNING `+containerLogColumns, append(key.args(), lease)...))
		if errors.Is(err, ErrMissing) {
			return nil
		}
		if err == nil {
			queue.Work, queue.Lease = &record, lease
		}
		return err
	})
	return queue, err
}

func (r ContainerLogReceipt) valid(now time.Time) bool {
	if !validLabel.MatchString(r.Lease) || len(r.Lines) > 100 ||
		r.Status != "ready" && (r.Status != "unavailable" || len(r.Lines) != 0) {
		return false
	}
	for _, line := range r.Lines {
		if !line.Valid() || line.Time.After(now.Add(30*time.Second)) {
			return false
		}
	}
	return true
}

func (s Store) publishContainerLog(ctx context.Context, token string, key containerScope, id string, r ContainerLogReceipt) error {
	if !r.valid(time.Now()) {
		return ErrInvalid
	}
	raw, err := json.Marshal(r.Lines)
	if err != nil {
		return err
	}
	return dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		if err := lockContainerAgent(ctx, tx, token, key); err != nil {
			return err
		}
		args := append(key.args(), id, r.Lease, r.Status, string(raw))
		record, err := scanContainerLog(tx.QueryRowContext(ctx, `UPDATE cmp_container_monitor_logs s SET status=$7,result=$8::jsonb
			WHERE `+containerKey+` AND id=$5 AND lease=$6 AND status='claimed' AND lease_until>statement_timestamp()
			AND expires_at>statement_timestamp() AND lines>=COALESCE(jsonb_array_length(NULLIF($8::jsonb,'null'::jsonb)),0)
			AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(COALESCE(NULLIF($8::jsonb,'null'::jsonb),'[]'::jsonb)) x
				WHERE (x->>'at')::timestamptz<s.started_at)
			RETURNING `+containerLogColumns, args...))
		if errors.Is(err, ErrMissing) {
			var replay bool
			err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM cmp_container_monitor_logs s WHERE `+containerKey+
				` AND id=$5 AND lease=$6 AND status=$7 AND result=$8::jsonb AND expires_at>statement_timestamp())`, args...).Scan(&replay)
			if err == nil && !replay {
				return ErrConflict
			}
			return err
		}
		if err != nil {
			return err
		}
		actor, err := identity.NewStore(tx).AuthenticateRequest(ctx, token)
		if err != nil {
			return err
		}
		return auditContainerLog(ctx, tx, actor, key, record.UID, id, "container_log_"+record.Status)
	})
}
