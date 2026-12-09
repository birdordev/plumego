package localruntime

import (
	"os"
	"testing"
	"time"
)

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
	}
	if !compose || !standalone {
		t.Fatal("expected both Docker Compose and standalone Colima containers")
	}
}
