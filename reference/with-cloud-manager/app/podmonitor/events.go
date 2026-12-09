package podmonitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/birdordev/plumego/router"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

const DiagnosticsMigration = "0381_pod_diagnostics"
const eventsRoute = NamespaceRoute + "/events"
const podEventsRoute = podRoute + "/events"
const EventBatchSize = 150

type EventPage struct {
	Items []provider.PodEvent `json:"items"`
}

func (s Store) publishEvents(ctx context.Context, r *http.Request, req request) (any, error) {
	var body EventPage
	if err := decode(r, &body, MaxBatchBytes); err != nil {
		return nil, err
	}
	if body.Items == nil || len(body.Items) > EventBatchSize {
		return nil, ErrInvalid
	}
	seen := map[string]bool{}
	now := time.Now()
	for _, event := range body.Items {
		if !event.Valid() || seen[event.UID] || event.At.After(now.Add(time.Minute)) || event.At.Before(now.Add(-7*24*time.Hour)) {
			return nil, ErrInvalid
		}
		seen[event.UID] = true
	}
	raw, err := json.Marshal(body.Items)
	if err != nil {
		return nil, err
	}
	err = s.withSource(ctx, req.token, req.scope, req.key, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO cmp_pod_monitor_events(tenant_id,project_id,cluster_id,namespace,event_uid,pod_uid,seen_at,body)
			SELECT $1,$2,$3,$4,event->>'uid',event->>'pod_uid',(event->>'at')::timestamptz,event
			FROM jsonb_array_elements($5::jsonb) AS items(event)
			ON CONFLICT (tenant_id,project_id,cluster_id,namespace,event_uid) DO UPDATE SET seen_at=excluded.seen_at,body=excluded.body
			WHERE cmp_pod_monitor_events.pod_uid=excluded.pod_uid AND cmp_pod_monitor_events.seen_at<=excluded.seen_at`,
			append(scopeArgs(req), string(raw))...)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM cmp_pod_monitor_events WHERE
			(tenant_id,project_id,cluster_id,namespace)=($1,$2,$3,$4) AND seen_at<statement_timestamp()-interval '7 days'`, scopeArgs(req)...)
		return err
	})
	return map[string]int{"events": len(body.Items)}, err
}

func (s Store) readEvents(ctx context.Context, r *http.Request, req request) (any, error) {
	uid := router.Param(r, "uid")
	if r.URL.RawQuery != "" || uid != "" && !provider.ValidWorkloadUID(uid) {
		return nil, ErrInvalid
	}
	result := EventPage{Items: []provider.PodEvent{}}
	err := s.read(ctx, req.token, req.scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		if _, err := readScope(ctx, tx, req.scope, req.key); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT body FROM cmp_pod_monitor_events
			WHERE (tenant_id,project_id,cluster_id,namespace)=($1,$2,$3,$4)
			AND ($5='' OR pod_uid=$5) AND seen_at>=statement_timestamp()-interval '7 days' AND ($5<>'' OR body->>'type'='Warning')
			ORDER BY seen_at DESC,event_uid LIMIT 50`, append(scopeArgs(req), uid)...)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			var event provider.PodEvent
			if err := json.Unmarshal(raw, &event); err != nil {
				return err
			}
			result.Items = append(result.Items, event)
		}
		return rows.Err()
	})
	return result, err
}
