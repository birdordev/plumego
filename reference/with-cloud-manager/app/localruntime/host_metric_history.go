package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/migrations"
)

const HostDetailHistoryMigration = "0392_local_host_detail_history"
const hostMetricHistoryRoute = connectorRoute + "/host-metric-history"

type HostMetricHistoryQuery struct {
	Resource string
	Window   string
	Metric   string
	Entity   string
	Until    *time.Time
}

type HostMetricPoint struct {
	At            time.Time      `json:"at"`
	Value         *int64         `json:"value,omitempty"`
	State         *string        `json:"state,omitempty"`
	Samples       int            `json:"samples"`
	FailedSamples int            `json:"failed_samples,omitempty"`
	StateCounts   map[string]int `json:"state_counts,omitempty"`
}

type HostMetricHistory struct {
	Metric string            `json:"metric"`
	Entity string            `json:"entity,omitempty"`
	Step   int               `json:"step_seconds"`
	Items  []HostMetricPoint `json:"items"`
}

func hostMetricPath(metric, entity string) ([]string, bool) {
	switch metric {
	case "service_state":
		return []string{"services", entity}, hostServiceName.MatchString(entity)
	case "service_restarts":
		return []string{"service_restarts", entity}, hostServiceName.MatchString(entity)
	}
	if suffix, found := strings.CutPrefix(metric, "pressure_"); found {
		return hostPressurePath(suffix, entity)
	}
	var collection, key string
	switch metric {
	case "load_1m":
		collection, key = "load", "one_milli"
	case "load_5m":
		collection, key = "load", "five_milli"
	case "load_15m":
		collection, key = "load", "fifteen_milli"
	case "tasks_runnable":
		collection, key = "tasks", "runnable"
	case "tasks_total":
		collection, key = "tasks", "total"
	case "swap_used":
		collection, key = "swap", "used_bytes"
	case "swap_total":
		collection, key = "swap", "total_bytes"
	case "disk_read":
		collection, key = "disks", "read_bytes_per_second"
	case "disk_write":
		collection, key = "disks", "write_bytes_per_second"
	case "disk_read_ops":
		collection, key = "disks", "read_ops_per_second"
	case "disk_write_ops":
		collection, key = "disks", "write_ops_per_second"
	case "disk_read_latency":
		collection, key = "disks", "read_latency_us"
	case "disk_write_latency":
		collection, key = "disks", "write_latency_us"
	case "disk_busy":
		collection, key = "disks", "busy_bps"
	case "network_receive":
		collection, key = "interfaces", "receive_bytes_per_second"
	case "network_transmit":
		collection, key = "interfaces", "transmit_bytes_per_second"
	case "network_receive_drops":
		collection, key = "interfaces", "receive_drops_per_second"
	case "network_transmit_drops":
		collection, key = "interfaces", "transmit_drops_per_second"
	case "network_receive_packets":
		collection, key = "interfaces", "receive_packets_per_second"
	case "network_transmit_packets":
		collection, key = "interfaces", "transmit_packets_per_second"
	case "network_receive_errors":
		collection, key = "interfaces", "receive_errors_per_second"
	case "network_transmit_errors":
		collection, key = "interfaces", "transmit_errors_per_second"
	case "filesystem_used":
		collection, key = "filesystems", "used_bytes"
	case "filesystem_available":
		collection, key = "filesystems", "available_bytes"
	case "filesystem_total":
		collection, key = "filesystems", "total_bytes"
	case "filesystem_used_inodes":
		collection, key = "filesystems", "used_inodes"
	case "filesystem_total_inodes":
		collection, key = "filesystems", "total_inodes"
	default:
		return nil, false
	}
	if collection == "load" || collection == "swap" || collection == "tasks" {
		return []string{collection, key}, entity == ""
	}
	return []string{collection, entity, key}, validLabel.MatchString(entity)
}

func hostPressurePath(metric, entity string) ([]string, bool) {
	mode, window, _ := strings.Cut(metric, "_")
	if !validHostPressureResource(entity) || mode != "some" && (mode != "full" || entity == "cpu") {
		return nil, false
	}
	var field string
	switch window {
	case "10s":
		field = "ten_second_bps"
	case "60s":
		field = "sixty_second_bps"
	case "300s":
		field = "three_hundred_second_bps"
	default:
		return nil, false
	}
	return []string{"pressure", entity, mode, field}, true
}

func (s Store) HostMetricHistory(ctx context.Context, token string, scope identity.Scope, id string, query HostMetricHistoryQuery) (HostMetricHistory, error) {
	span, step := hostHistoryWindow(query.Window)
	result := HostMetricHistory{Metric: query.Metric, Entity: query.Entity, Step: step, Items: []HostMetricPoint{}}
	path, ok := hostMetricPath(query.Metric, query.Entity)
	if span == 0 || !ok || !validAssetID.MatchString(query.Resource) ||
		query.Until != nil && (query.Metric != "service_restarts" || query.Window != "1h" ||
			query.Until.IsZero() || query.Until.Year() < 1 || query.Until.Year() > 9999 || !query.Until.Truncate(time.Minute).Equal(*query.Until)) {
		return result, ErrInvalid
	}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		if _, err := readConnector(ctx, tx, scope, id); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, migrations.LocalHostMetricHistory(), scope.Tenant, scope.Project, id,
			query.Resource, int(span.Seconds()), step, path, query.Metric == "service_state", query.Metric == "service_restarts", query.Until)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			var point HostMetricPoint
			var counts []byte
			if err := rows.Scan(&point.At, &point.Value, &point.State, &point.Samples, &point.FailedSamples, &counts); err != nil {
				return err
			}
			if len(counts) != 0 {
				if err := json.Unmarshal(counts, &point.StateCounts); err != nil {
					return err
				}
			}
			result.Items = append(result.Items, point)
		}
		return rows.Err()
	})
	return result, err
}

func readHostMetricHistory(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || r.ContentLength != 0 || values.Get("resource") == "" || values.Get("window") == "" || values.Get("metric") == "" {
		return nil, ErrInvalid
	}
	for key, entries := range values {
		switch key {
		case "resource", "window", "metric", "entity", "until":
			if len(entries) != 1 || entries[0] == "" {
				return nil, ErrInvalid
			}
		default:
			return nil, ErrInvalid
		}
	}
	query := HostMetricHistoryQuery{
		Resource: values.Get("resource"), Window: values.Get("window"), Metric: values.Get("metric"), Entity: values.Get("entity"),
	}
	if value := values.Get("until"); value != "" {
		until, err := time.Parse(time.RFC3339, value)
		if err != nil {
			return nil, ErrInvalid
		}
		query.Until = &until
	}
	return store.HostMetricHistory(ctx, req.token, req.scope, req.id, query)
}
