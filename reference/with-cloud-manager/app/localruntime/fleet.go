package localruntime

import (
	"slices"
	"strings"
	"time"
	"with-cloud-manager/internal/provider/redfish"

	"with-cloud-manager/internal/provider"
)

const (
	FleetKind        = "k3s-fleet"
	FleetNodeKind    = "k3s-fleet-node"
	FleetMetricMax   = 1<<53 - 1
	MaxFleetTimeline = 8
)

type FleetSample struct {
	ObservedAt   time.Time         `json:"observed_at"`
	PlanSHA256   string            `json:"plan_sha256,omitempty"`
	APIReady     *bool             `json:"api_ready,omitempty"`
	APILatencyMS int64             `json:"api_latency_ms,omitempty"`
	PodConnector string            `json:"pod_connector,omitempty"`
	Rack         string            `json:"rack,omitempty"`
	SystemUUID   string            `json:"system_uuid,omitempty"`
	NodeUID      string            `json:"node_uid,omitempty"`
	Role         string            `json:"role,omitempty"`
	Host         string            `json:"host,omitempty"`
	Service      string            `json:"service,omitempty"`
	Node         string            `json:"node,omitempty"`
	Power        string            `json:"power,omitempty"`
	Hardware     string            `json:"hardware,omitempty"`
	Etcd         *bool             `json:"etcd,omitempty"`
	Metrics      map[string]uint64 `json:"metrics,omitempty"`
	Timeline     []FleetEvent      `json:"timeline,omitempty"`
}

type FleetEvent struct {
	At    time.Time `json:"at"`
	Layer string    `json:"layer"`
	State string    `json:"state"`
}

func FleetState(layer, value string) bool {
	switch layer {
	case "power":
		return slices.Contains([]string{"on", "off", "unknown"}, value)
	case "hardware":
		return slices.Contains([]string{"ok", "warning", "critical", "unknown"}, value)
	case "host":
		return slices.Contains([]string{"reachable", "unreachable", "unknown"}, value)
	case "service":
		return slices.Contains([]string{"active", "inactive", "failed", "activating", "deactivating", "unknown"}, value)
	case "node":
		return slices.Contains([]string{"ready", "not_ready", "cordoned", "identity_mismatch", "unknown"}, value)
	case "etcd", "api":
		return slices.Contains([]string{"ready", "not_ready", "unknown"}, value)
	}
	return false
}

func FleetMetric(name string) bool {
	switch name {
	case "disk_total_kib", "disk_available_kib", "inodes_total", "inodes_available",
		"memory_total_kib", "memory_available_kib", "cpu_total_ticks", "cpu_idle_ticks",
		"disk_read_sectors_total", "disk_written_sectors_total", "disk_io_milliseconds_total",
		"network_receive_bytes_total", "network_transmit_bytes_total", "network_receive_drops_total", "network_transmit_drops_total",
		"tls_warning_recent", "disk_warning_recent", "etcd_warning_recent", "timeout_warning_recent",
		"certificate_not_after_seconds", "etcd_wal_fsync_average_microseconds", "host_cpu_busy_permille":
		return true
	}
	return false
}

func (f FleetSample) valid(kind string) bool {
	if f.ObservedAt.IsZero() || f.APILatencyMS < 0 || f.APILatencyMS > 120000 || len(f.Timeline) > MaxFleetTimeline {
		return false
	}
	if kind == FleetKind {
		if f.APIReady == nil || (f.PodConnector != "" && !validLabel.MatchString(f.PodConnector)) ||
			(f.PlanSHA256 != "" && !validSHA(f.PlanSHA256)) ||
			f.Role != "" || f.SystemUUID != "" || f.NodeUID != "" || f.Host != "" || f.Node != "" ||
			f.Service != "" || f.Power != "" || f.Hardware != "" || f.Etcd != nil || f.Rack != "" || len(f.Metrics) != 0 {
			return false
		}
	} else if f.APIReady != nil || f.PlanSHA256 != "" || f.APILatencyMS != 0 || f.PodConnector != "" ||
		(f.Role != "server" && f.Role != "agent") || (f.Role == "agent" && f.Etcd != nil) ||
		!redfish.ValidUUID(f.SystemUUID) || f.SystemUUID != strings.ToLower(f.SystemUUID) ||
		(f.Rack != "" && !validLabel.MatchString(f.Rack)) || (f.NodeUID != "" && !provider.ValidWorkloadUID(f.NodeUID)) ||
		!FleetState("host", f.Host) || !FleetState("node", f.Node) || !FleetState("service", f.Service) ||
		!FleetState("power", f.Power) || !FleetState("hardware", f.Hardware) || len(f.Metrics) > 22 {
		return false
	}
	for key, val := range f.Metrics {
		if !FleetMetric(key) || val > FleetMetricMax {
			return false
		}
	}
	var previous time.Time
	for _, event := range f.Timeline {
		if event.At.IsZero() || event.At.After(f.ObservedAt) || event.At.Before(previous) ||
			!FleetState(event.Layer, event.State) || (kind == FleetKind) != (event.Layer == "api") ||
			(event.Layer == "etcd" && f.Role != "server") {
			return false
		}
		previous = event.At
	}
	return true
}
