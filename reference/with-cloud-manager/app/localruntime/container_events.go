package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/internal/identity"
)

type capturedContainerEvent struct {
	ID   string `json:"id"`
	Code string `json:"code"`
}

func containerChanges(previous, current []MonitoredContainer) []capturedContainerEvent {
	byID := make(map[string]MonitoredContainer, len(previous))
	for _, item := range previous {
		byID[item.ID] = item
	}
	events := []capturedContainerEvent{}
	for _, item := range current {
		last, existed := byID[item.ID]
		delete(byID, item.ID)
		if !existed {
			events = append(events, capturedContainerEvent{item.ID, "discovered"})
		}
		if existed && last.State != item.State {
			events = append(events, capturedContainerEvent{item.ID, "state_changed"})
		}
		if existed && last.Health != item.Health {
			events = append(events, capturedContainerEvent{item.ID, "health_changed"})
		}
		if existed && (item.Restarts > last.Restarts || item.Started != nil && last.Started != nil && item.Started.After(*last.Started)) {
			events = append(events, capturedContainerEvent{item.ID, "restarted"})
		}
		if item.OOMKilled && !last.OOMKilled {
			events = append(events, capturedContainerEvent{item.ID, "oom_killed"})
		}
	}
	for id := range byID {
		events = append(events, capturedContainerEvent{id, "removed"})
	}
	return events
}

func saveContainerEvents(ctx context.Context, tx *sql.Tx, key containerScope, at time.Time, previous []byte, current []MonitoredContainer) error {
	var old []MonitoredContainer
	if previous != nil {
		if err := json.Unmarshal(previous, &old); err != nil {
			return err
		}
	}
	data, err := json.Marshal(containerChanges(old, current))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cmp_container_monitor_events (tenant_id,project_id,connector_id,engine,at,container_id,code)
		SELECT $1,$2,$3,$4,$5,e.id,e.code FROM jsonb_to_recordset($6::jsonb) AS e(id text,code text)
		ON CONFLICT DO NOTHING`, append(key.args(), at, string(data))...)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM cmp_container_monitor_events s WHERE `+containerKey+
		` AND s.at<statement_timestamp()-interval '7 days'`, key.args()...)
	return err
}

func (s Store) containerEvents(ctx context.Context, token string, key containerScope, uid string) ([]ContainerEvent, error) {
	items := []ContainerEvent{}
	err := s.read(ctx, token, key.Scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		if _, _, err := readContainerSnapshot(ctx, tx, key); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT s.at,s.code FROM cmp_container_monitor_events s WHERE `+containerKey+
			` AND s.container_id=$5 AND s.at>=statement_timestamp()-interval '7 days' ORDER BY s.at DESC,s.code LIMIT 50`, append(key.args(), uid)...)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			var item ContainerEvent
			if err := rows.Scan(&item.At, &item.Code); err != nil {
				return err
			}
			items = append(items, item)
		}
		return rows.Err()
	})
	return items, err
}
