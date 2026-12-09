package localruntime

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDockerContainerDiagnosticProjection(t *testing.T) {
	frame := func(stream byte, value string) []byte {
		header := make([]byte, 8)
		header[0] = stream
		binary.BigEndian.PutUint32(header[4:], uint32(len(value)))
		return append(header, value...)
	}
	raw := append(frame(2, "2026-01-01T00:00:02Z out of memory private-value\n"),
		frame(1, "2026-01-01T00:00:01Z starting private-value\n")...)
	lines, err := projectDockerLogs(raw, false, 100)
	if err != nil || len(lines) != 2 || lines[0].Code != "startup" || lines[1].Code != "out_of_memory" {
		t.Fatalf("incorrect multiplexed diagnostic lines: %+v %v", lines, err)
	}
	data, err := json.Marshal(lines)
	if err != nil || strings.Contains(string(data), "private-value") {
		t.Fatal("raw Docker log text was serialized")
	}
	if _, err := projectDockerLogs(raw[:len(raw)-1], false, 100); err == nil {
		t.Fatal("accepted an incomplete Docker log frame")
	}
}

func TestContainerMonitorScopeAndNetworkRates(t *testing.T) {
	input := dockerSource{Projects: []string{"approved"}, Containers: []string{"debug"}}
	if !input.allowsContainer(map[string]string{projectLabel: "approved"}, nil) ||
		!input.allowsContainer(nil, []string{"/debug"}) || input.allowsContainer(nil, []string{"/unapproved-debug"}) ||
		input.allowsContainer(map[string]string{projectLabel: "foreign"}, []string{"/debug"}) {
		t.Fatal("container allowlist matched an unrelated object")
	}
	before := map[string]dockerNetworkStats{"eth0": {RX: 100, TX: 200}, "eth1": {RX: 50, TX: 50}}
	after := map[string]dockerNetworkStats{"eth0": {RX: 160, TX: 270}, "eth1": {RX: 60, TX: 50}}
	rx, tx := networkRates(before, after, 2*time.Second)
	if rx == nil || tx == nil || *rx != 35 || *tx != 35 {
		t.Fatalf("unexpected interface rates: %v %v", rx, tx)
	}
	after["eth1"] = dockerNetworkStats{}
	if rx, tx := networkRates(before, after, time.Second); rx != nil || tx != nil {
		t.Fatal("network counter reset produced a rate")
	}
}

func TestLiveDockerContainerMonitor(t *testing.T) {
	path := os.Getenv("CLOUD_MANAGER_LIVE_CONTAINER_PROFILE")
	if path == "" {
		t.Skip("CLOUD_MANAGER_LIVE_CONTAINER_PROFILE requires an isolated Docker fixture")
	}
	config, err := readCollectorConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	sources := config.monitoredDockerSources()
	if len(sources) != 1 {
		t.Fatal("expected one Docker test engine")
	}
	source := sources[0]
	client, closeClient, err := localDockerClient(source.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer closeClient()
	feed := dockerMonitorFeed{source: source}
	first, err := feed.observe(t.Context(), client, "http://docker")
	if err != nil || len(first) != 2 {
		t.Fatalf("initial Docker observation: count=%d error=%v", len(first), err)
	}
	time.Sleep(time.Second)
	second, err := feed.observe(t.Context(), client, "http://docker")
	if err != nil || len(second) != 2 {
		t.Fatalf("second Docker observation: count=%d error=%v", len(second), err)
	}
	var compose, standalone bool
	for _, item := range second {
		if item.Usage == nil || item.Usage.Memory == nil || item.Usage.CPU == nil {
			t.Fatalf("Docker engine returned no CPU/memory for %s", item.Name)
		}
		compose = compose || item.Project != ""
		standalone = standalone || item.Project == ""
		if source.MonitorLogs {
			work := ContainerLog{UID: item.ID, Started: item.Started.Truncate(time.Microsecond), Lines: 20}
			lines, err := dockerDiagnosticLines(t.Context(), client, "http://docker", source, work)
			if err != nil || len(lines) == 0 || lines[0].Code != "startup" {
				t.Fatalf("Docker diagnostic projection for %s: %+v %v", item.Name, lines, err)
			}
		}
	}
	if !compose || !standalone {
		t.Fatal("expected both Docker Compose and standalone Colima containers")
	}
}
