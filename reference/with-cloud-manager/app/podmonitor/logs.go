package podmonitor

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/birdordev/plumego/router"
	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

const logRequestsRoute = podRoute + "/logs"
const logClaimRoute = NamespaceRoute + "/logs/claim"
const logResultRoute = NamespaceRoute + "/logs/results/:log"

type LogSelection struct {
	Container string `json:"container"`
	Previous  bool   `json:"previous"`
	Lines     int    `json:"lines"`
}
type LogResult struct {
	ID      string `json:"id"`
	UID     string `json:"uid"`
	PodName string `json:"pod_name"`
	LogSelection
	Status    string                    `json:"status"`
	ExpiresAt time.Time                 `json:"expires_at"`
	Result    []provider.DiagnosticLine `json:"result,omitempty"`
}
type LogQueue struct {
	Work *LogResult `json:"work,omitempty"`
}
type LogReceipt struct {
	Status string                    `json:"status"`
	Lines  []provider.DiagnosticLine `json:"lines,omitempty"`
}

const logColumns = `id,pod_uid,pod_name,container,previous,lines,status,expires_at,result`
const logScope = `(tenant_id,project_id,cluster_id,namespace)=($1,$2,$3,$4)`

func scanLog(row interface{ Scan(...any) error }) (LogResult, error) {
	var result LogResult
	var raw []byte
	err := row.Scan(&result.ID, &result.UID, &result.PodName, &result.Container, &result.Previous, &result.Lines,
		&result.Status, &result.ExpiresAt, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return result, ErrMissing
	}
	if err == nil && raw != nil {
		err = json.Unmarshal(raw, &result.Result)
	}
	return result, err
}

func (s Store) requestLog(ctx context.Context, r *http.Request, req request) (any, error) {
	uid := router.Param(r, "uid")
	if !provider.ValidWorkloadUID(uid) {
		return nil, ErrInvalid
	}
	var body LogSelection
	if err := decode(r, &body, 4096); err != nil {
		return nil, err
	}
	if body.Lines == 0 {
		body.Lines = 100
	}
	if !provider.ValidWorkloadNamespace(body.Container) || body.Lines < 1 || body.Lines > 500 {
		return nil, ErrInvalid
	}
	var result LogResult
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, req.token, req.scope)
		if err != nil {
			return err
		}
		scope, err := readScope(ctx, tx, req.scope, req.key)
		if err != nil {
			return err
		}
		if scope.Source != "current" || !scope.LogAvailable {
			return ErrConflict
		}
		pod, err := scanPod(tx.QueryRowContext(ctx, `SELECT p.document,p.state`+podJoin+` AND p.uid=$5`, append(scopeArgs(req), uid)...))
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(pod.Containers, func(item provider.MonitoredContainer) bool { return item.Name == body.Container }) {
			return ErrInvalid
		}
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM cmp_pod_monitor_log_requests WHERE `+logScope+
			` AND expires_at>clock_timestamp()`, scopeArgs(req)...).Scan(&count); err != nil {
			return err
		}
		if count >= 32 {
			return ErrConflict
		}
		result, err = scanLog(tx.QueryRowContext(ctx, `INSERT INTO cmp_pod_monitor_log_requests
			(tenant_id,project_id,cluster_id,namespace,id,pod_uid,pod_name,container,previous,lines,requester,status,expires_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,'pending',clock_timestamp()+interval '5 minutes')
			RETURNING `+logColumns, append(scopeArgs(req), rand.Text(), uid, pod.Name, body.Container, body.Previous, body.Lines, actor.Principal)...))
		if err != nil {
			return err
		}
		return auditLog(ctx, tx, actor, result.ID, uid, "pod_log_requested")
	})
	return result, err
}

func (s Store) getLog(ctx context.Context, r *http.Request, req request) (any, error) {
	uid, id := router.Param(r, "uid"), router.Param(r, "log")
	if r.URL.RawQuery != "" || !provider.ValidWorkloadUID(uid) || !provider.ValidWorkloadUID(id) {
		return nil, ErrInvalid
	}
	var result LogResult
	err := s.read(ctx, req.token, req.scope, func(tx *sql.Tx, actor identity.Scope) error {
		if _, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Manage); err != nil {
			return err
		}
		var err error
		result, err = scanLog(tx.QueryRowContext(ctx, `SELECT `+logColumns+` FROM cmp_pod_monitor_log_requests WHERE `+logScope+
			` AND id=$5 AND pod_uid=$6 AND requester=$7 AND expires_at>clock_timestamp()`, append(scopeArgs(req), id, uid, actor.Principal)...))
		return err
	})
	return result, err
}

func (s Store) claimLog(ctx context.Context, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	queue := LogQueue{}
	err := s.withSource(ctx, req.token, req.scope, req.key, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE cmp_pod_monitor_scopes s SET logs_at=clock_timestamp() WHERE `+scopeKey+
			` AND (logs_at IS NULL OR logs_at<statement_timestamp()-interval '20 seconds')`, scopeArgs(req)...); err != nil {
			return err
		}

		if _, err := tx.ExecContext(ctx, `DELETE FROM cmp_pod_monitor_log_requests WHERE `+logScope+
			` AND expires_at<=clock_timestamp()`, scopeArgs(req)...); err != nil {
			return err
		}
		record, err := scanLog(tx.QueryRowContext(ctx, `UPDATE cmp_pod_monitor_log_requests SET status='claimed' WHERE `+logScope+
			` AND id=(SELECT id FROM cmp_pod_monitor_log_requests WHERE `+logScope+
			` AND status='pending' ORDER BY expires_at,id LIMIT 1) RETURNING `+logColumns, scopeArgs(req)...))
		if errors.Is(err, ErrMissing) {
			return nil
		}
		if err != nil {
			return err
		}
		queue.Work = &record
		return nil
	})
	return queue, err
}

func (s Store) putLog(ctx context.Context, r *http.Request, req request) (any, error) {
	id := router.Param(r, "log")
	if !provider.ValidWorkloadUID(id) {
		return nil, ErrInvalid
	}
	var receipt LogReceipt
	if err := decode(r, &receipt, 65536); err != nil {
		return nil, err
	}
	if receipt.Status == "ready" && len(receipt.Lines) > 500 || receipt.Status == "unavailable" && len(receipt.Lines) != 0 ||
		receipt.Status != "ready" && receipt.Status != "unavailable" {
		return nil, ErrInvalid
	}
	for _, line := range receipt.Lines {
		if !line.Valid() {
			return nil, ErrInvalid
		}
	}
	data, err := json.Marshal(receipt.Lines)
	if err != nil {
		return nil, err
	}
	err = s.withSource(ctx, req.token, req.scope, req.key, func(tx *sql.Tx) error {
		record, err := scanLog(tx.QueryRowContext(ctx, `UPDATE cmp_pod_monitor_log_requests SET status=$6,result=$7::jsonb
			WHERE `+logScope+` AND id=$5 AND status='claimed' AND expires_at>clock_timestamp()
			  AND lines>=jsonb_array_length(COALESCE(NULLIF($7::jsonb,'null'::jsonb),'[]'::jsonb))
			RETURNING `+logColumns, append(scopeArgs(req), id, receipt.Status, string(data))...))
		if errors.Is(err, ErrMissing) {
			var replay bool
			err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM cmp_pod_monitor_log_requests WHERE `+logScope+
				` AND id=$5 AND status=$6 AND result=$7::jsonb AND expires_at>clock_timestamp())`,
				append(scopeArgs(req), id, receipt.Status, string(data))...).Scan(&replay)
			if err == nil && !replay {
				return ErrConflict
			}
			return err
		}
		if err != nil {
			return err
		}
		auth := identity.NewStore(tx)
		agent, err := auth.AuthenticateRequest(ctx, req.token)
		if err != nil {
			return err
		}
		agent.Project = req.scope.Project
		return auditLog(ctx, tx, agent, id, record.UID, "pod_log_"+receipt.Status)
	})
	return map[string]string{"id": id}, err
}

func auditLog(ctx context.Context, tx *sql.Tx, actor identity.Scope, id, uid, action string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,outcome,occurred_at)
		VALUES ($1,$2,'project_access',$3,$4,'pod_log','',$5,'accepted',clock_timestamp())`,
		actor.Tenant, actor.Project, action, uid+"/"+id, actor.Principal)
	return err
}
