package fleet

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed scripts/observe.sh
var observeScript string

type FleetObservation struct {
	Site         string            `json:"site"`
	At           time.Time         `json:"observed_at"`
	APIReady     bool              `json:"api_ready"`
	APILatencyMS int64             `json:"api_latency_ms"`
	Nodes        []NodeObservation `json:"nodes"`
}

type NodeObservation struct {
	UID         string            `json:"uid,omitempty"`
	Allocatable ResourceAmount    `json:"allocatable"`
	Name        string            `json:"name"`
	Role        string            `json:"role"`
	Reachable   bool              `json:"reachable"`
	Condition   string            `json:"condition"`
	EtcdReady   *bool             `json:"etcd_ready,omitempty"`
	Service     string            `json:"service,omitempty"`
	Metrics     map[string]uint64 `json:"metrics,omitempty"`
}

var observationFields = map[string][]string{
	"disk":          {"disk_total_kib", "disk_available_kib"},
	"inode":         {"inodes_total", "inodes_available"},
	"mem_total":     {"memory_total_kib"},
	"mem_available": {"memory_available_kib"},
	"cpu":           {"cpu_total_ticks", "cpu_idle_ticks"},
	"io":            {"disk_read_sectors_total", "disk_written_sectors_total", "disk_io_milliseconds_total"},
	"net":           {"network_receive_bytes_total", "network_transmit_bytes_total", "network_receive_drops_total", "network_transmit_drops_total"},
	"diagnostic":    {"tls_warning_recent", "disk_warning_recent", "etcd_warning_recent", "timeout_warning_recent"},
	"cert":          {"certificate_not_after_seconds"},
	"etcd_fsync":    {"etcd_wal_fsync_average_microseconds"},
}

func (s Station) Observe(ctx context.Context) FleetObservation {
	observation := FleetObservation{Site: s.Plan.Site, At: time.Now().UTC(), Nodes: make([]NodeObservation, len(s.Plan.Nodes))}
	start := time.Now()
	var cluster map[string]ClusterNode
	// 单台 Server 失联时，继续观测其余节点。
	for _, server := range s.Plan.Nodes[:3] {
		probe, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := s.readyAPI(probe, server)
		if err == nil {
			observation.APIReady = true
			observation.APILatencyMS = time.Since(start).Milliseconds()
			cluster, _ = s.clusterNodes(probe, server, true)
		}
		cancel()
		if observation.APIReady {
			break
		}
	}
	// 限制并发读取，每个目标都保留一条观测记录。
	var group sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i, node := range s.Plan.Nodes {
		group.Go(func() {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				observation.Nodes[i] = NodeObservation{Name: node.Name, Role: node.Role, Condition: "unknown"}
				return
			}
			observation.Nodes[i] = s.observeNode(ctx, node, cluster[node.Name])
		})
	}
	group.Wait()
	return observation
}

func (s Station) observeNode(ctx context.Context, node Node, remoteNode ClusterNode) NodeObservation {
	result := NodeObservation{Name: node.Name, Role: node.Role, Condition: "unknown"}
	if remoteNode.matches(node) {
		result.UID = remoteNode.Metadata.UID
		result.Allocatable = amounts(remoteNode.Status.Allocatable)
		result.Condition = "not_ready"
		if remoteNode.Ready() {
			result.Condition = "ready"
			if remoteNode.Spec.Unschedulable {
				result.Condition = "cordoned"
			}
		}
	} else if remoteNode.Metadata.UID != "" {
		result.Condition = "identity_mismatch"
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	data, err := s.Remote.Run(ctx, node, observeScript, []string{node.SystemID, node.Role}, nil)
	if err == nil {
		result.Service, result.Metrics = parseObservation(data)
		result.Reachable = result.Service != ""
	}
	if node.Role == "server" {
		data, err := s.Kubernetes(ctx, node, nil, "get", "--raw=/readyz?verbose")
		if err == nil {
			ready := strings.Contains(string(data), "[+]etcd ok") && strings.Contains(string(data), "[+]etcd-readiness ok")
			result.EtcdReady = &ready
		}
	}
	return result
}

func parseObservation(data []byte) (string, map[string]uint64) {
	metrics := make(map[string]uint64)
	var service string
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if fields[0] == "service" && len(fields) == 2 {
			switch fields[1] {
			case "active", "inactive", "failed", "activating", "deactivating", "unknown":
				service = fields[1]
			}
		}
		names := observationFields[fields[0]]
		if len(names) != len(fields)-1 {
			continue
		}
		for i, name := range names {
			value, err := strconv.ParseUint(fields[i+1], 10, 64)
			if err != nil {
				continue
			}
			previous, exists := metrics[name]
			if fields[0] != "cert" || !exists || value < previous {
				metrics[name] = value
			}
		}
	}
	return service, metrics
}

func (o FleetObservation) Prometheus(output io.Writer) error {
	site := fmt.Sprintf("site=%q", o.Site)
	var report strings.Builder
	write := func(name, labels string, value any) {
		_, _ = fmt.Fprintf(&report, "cloud_manager_k3s_fleet_%s{%s} %v\n", name, labels, value)
	}
	write("observed_unixtime_seconds", site, o.At.Unix())
	write("api_ready", site, metricBool(o.APIReady))
	if o.APIReady {
		write("api_read_latency_seconds", site, float64(o.APILatencyMS)/1000)
	}
	for _, n := range o.Nodes {
		labels := fmt.Sprintf("%s,node=%q,role=%q", site, n.Name, n.Role)
		write("host_reachable", labels, metricBool(n.Reachable))
		write("node_observed", labels, metricBool(n.Condition != "unknown"))
		if n.Condition != "unknown" {
			write("node_ready", labels, metricBool(n.Condition == "ready" || n.Condition == "cordoned"))
		}
		if n.Reachable {
			write("service_active", labels, metricBool(n.Service == "active"))
		}
		if n.Role == "server" {
			write("etcd_observed", labels, metricBool(n.EtcdReady != nil))
		}
		if n.EtcdReady != nil {
			write("etcd_ready", labels, metricBool(*n.EtcdReady))
		}
		for _, name := range slices.Sorted(maps.Keys(n.Metrics)) {
			write(name, labels, n.Metrics[name])
		}
	}
	if _, err := io.WriteString(output, report.String()); err != nil {
		return errors.New("cannot write fleet metrics")
	}
	return nil
}

func metricBool(value bool) int {
	if value {
		return 1
	}
	return 0
}
