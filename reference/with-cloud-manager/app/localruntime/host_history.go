package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"time"

	"with-cloud-manager/internal/identity"
)

const HostHistoryMigration = "0389_local_host_history"
const hostHistoryRoute = connectorRoute + "/host-history"

type HostSample struct {
	At          time.Time `json:"at"`
	CPUMilli    int64     `json:"cpu_milli"`
	MemoryBytes int64     `json:"memory_bytes"`
	Samples     int       `json:"samples"`
}

type HostHistory struct {
	Resource string       `json:"resource"`
	Step     int          `json:"step_seconds"`
	Items    []HostSample `json:"items"`
}

func appendHostHistory(ctx context.Context, tx *sql.Tx, scope identity.Scope, id string, report Report, observed time.Time) error {
	if report.Resources == nil {
		return nil
	}
	var host Resource
	for _, resource := range *report.Resources {
		if resource.Kind != "linux-host" || resource.Utilization == nil {
			continue
		}
		if host.ID != "" {
			return nil
		}
		host = resource
	}
	if host.ID == "" {
		return nil
	}
	usage := host.Utilization
	if usage.Source != "linux-proc" || usage.MeasuredAt.After(observed.Add(30*time.Second)) ||
		observed.Sub(usage.MeasuredAt) > 2*time.Minute {
		return nil
	}
	minute := observed.UTC().Truncate(time.Minute)
	var details []byte
	if host.Host != nil {
		history := *host.Host
		history.Processes = nil
		history.Storage = nil
		history.ServiceControls = nil
		var err error
		details, err = json.Marshal(history)
		if err != nil {
			return err
		}
	}
	inserted, err := tx.ExecContext(ctx, `INSERT INTO cmp_local_host_samples
		(tenant_id,project_id,connector_id,resource_id,minute,measured_at,cpu_milli,memory_bytes,details)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb) ON CONFLICT DO NOTHING`,
		scope.Tenant, scope.Project, id, host.ID, minute, usage.MeasuredAt, usage.CPUMilli, usage.MemoryBytes, details)
	if err != nil {
		return err
	}
	if affected, err := inserted.RowsAffected(); err != nil || affected == 0 {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM cmp_local_host_samples`+operationScope+
		` AND minute<$4`, scope.Tenant, scope.Project, id, minute.Add(-7*24*time.Hour))
	return err
}

func (s Store) HostHistory(ctx context.Context, token string, scope identity.Scope, id, resource, window string) (HostHistory, error) {
	result := HostHistory{Resource: resource, Items: []HostSample{}}
	span, step := hostHistoryWindow(window)
	result.Step = step
	if span == 0 || !validAssetID.MatchString(resource) {
		return result, ErrInvalid
	}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		if _, err := readConnector(ctx, tx, scope, id); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT date_bin($6::bigint * INTERVAL '1 second',minute,TIMESTAMPTZ '2000-01-01T00:00:00Z'),
			ROUND(AVG(cpu_milli))::bigint,ROUND(AVG(memory_bytes))::bigint,COUNT(*)::integer
			FROM cmp_local_host_samples`+operationScope+
			` AND resource_id=$4 AND minute>=statement_timestamp()-$5::bigint * INTERVAL '1 second'
			GROUP BY 1 ORDER BY 1 LIMIT 350`, scope.Tenant, scope.Project, id, resource, int(span.Seconds()), result.Step)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			var sample HostSample
			if err := rows.Scan(&sample.At, &sample.CPUMilli, &sample.MemoryBytes, &sample.Samples); err != nil {
				return err
			}
			result.Items = append(result.Items, sample)
		}
		return rows.Err()
	})
	return result, err
}

func readHostHistory(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || r.ContentLength != 0 || len(query) != 2 || len(query["resource"]) != 1 || len(query["window"]) != 1 {
		return nil, ErrInvalid
	}
	return store.HostHistory(ctx, req.token, req.scope, req.id, query.Get("resource"), query.Get("window"))
}

func hostHistoryWindow(window string) (time.Duration, int) {
	switch window {
	case "1h":
		return time.Hour, 60
	case "24h":
		return 24 * time.Hour, 300
	case "7d":
		return 7 * 24 * time.Hour, 1800
	default:
		return 0, 0
	}
}
