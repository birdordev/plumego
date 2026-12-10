package fleet

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestFleetObservationMetrics(t *testing.T) {
	service, sample := parseObservation([]byte("service active\ninode 4000 321\ncert 1800000000\ncert 1900000000\nnet 100 120 1 2\nraw confidential message\n"))
	if service != "active" || sample["certificate_not_after_seconds"] != 1800000000 ||
		sample["network_transmit_drops_total"] != 2 || sample["inodes_available"] != 321 {
		t.Fatalf("observation mismatch: %s %v", service, sample)
	}
	o := FleetObservation{Site: "lab", At: time.Unix(12345, 0), APIReady: true, APILatencyMS: 12,
		Nodes: []NodeObservation{{Name: "server-a", Role: "server", Reachable: true, Service: service, Metrics: sample},
			{Name: "agent-a", Role: "agent", Condition: "unknown"}}}
	var output bytes.Buffer
	if err := o.Prometheus(&output); err != nil {
		t.Fatal(err)
	}
	text := output.String()
	if !strings.Contains(text, "api_read_latency_seconds{site=\"lab\"} 0.012") ||
		!strings.Contains(text, "etcd_observed{site=\"lab\",node=\"server-a\",role=\"server\"} 0") ||
		strings.Contains(text, "confidential") || strings.Contains(text, "node_ready{site=\"lab\",node=\"agent-a\"") {
		t.Fatalf("unexpected fleet metrics: %s", text)
	}
}
