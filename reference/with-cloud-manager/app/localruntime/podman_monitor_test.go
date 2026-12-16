package localruntime

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestPodmanMonitorConfiguration(t *testing.T) {
	source := dockerSource{Runtime: "podman", Name: "pod", EngineID: strings.Repeat("a", 64), Projects: []string{"check"}, Socket: "/run/user/1000/podman/podman.sock"}
	valid := func(s dockerSource) bool {
		return (collectorConfig{ContainerSources: []dockerSource{s}}).validContainerSources()
	}
	if !valid(source) || (collectorConfig{Docker: &source}).validContainerSources() {
		t.Fatal("invalid source separation")
	}
	for _, field := range []string{"identity", "profile", "runtime"} {
		bad := source
		switch field {
		case "identity":
			bad.EngineID = "abc"
		case "profile":
			bad.ColimaProfile = "dev"
		case "runtime":
			bad.Runtime = "other"
		}
		if valid(bad) {
			t.Fatal(field)
		}
	}
}

func TestPodmanMeasurement(t *testing.T) {
	at := time.Now()
	first := dockerMeasurement{podman: true, started: at.Add(-time.Minute)}
	first.Read = at
	first.CPU.CPUUsage.Total = 100
	first.Networks = map[string]dockerNetworkStats{"eth0": {RX: 100, TX: 50}}
	second := first
	second.Read = at.Add(2 * time.Second)
	second.CPU.CPUUsage.Total += 500000000
	second.Networks = map[string]dockerNetworkStats{"eth0": {RX: 300, TX: 90}}
	memory := int64(4096)
	second.Memory.Usage = &memory
	got := second.sample(first)
	if got == nil || got.CPU == nil || *got.CPU != 250 || got.Memory == nil || *got.Memory != 4096 || got.RX == nil || *got.RX != 100 || got.TX == nil || *got.TX != 20 {
		t.Fatal(got)
	}
	second.started = at
	if got := second.sample(first); got.CPU != nil || got.RX != nil || got.TX != nil {
		t.Fatal("restart inherited rates")
	}
}

func TestLivePodmanMonitor(t *testing.T) {
	socket := os.Getenv("CMP_TEST_PODMAN_MONITOR_SOCKET")
	if socket == "" {
		t.Skip("requires isolated rootless Podman")
	}
	ctx := t.Context()
	checkLiveRootlessPodman(t, ctx, ComposeProfile{Runtime: "podman", Socket: socket})
	client, closeClient, err := localDockerClient(socket)
	if err != nil {
		t.Fatal(err)
	}
	defer closeClient()
	engine, err := runtimeIdentity(ctx, client, "podman")
	if err != nil {
		t.Fatal(err)
	}
	feed := dockerMonitorFeed{source: dockerSource{Runtime: "podman", EngineID: engine, Projects: []string{"check"}, Name: "pod"}}
	const base = "http://docker"
	items, err := feed.observe(ctx, client, base)
	if err != nil || len(items) != 1 || items[0].Name != "testapp" || items[0].Started == nil || !items[0].Running() {
		t.Fatalf("inventory count=%d err=%v", len(items), err)
	}
	if os.Getenv("CMP_TEST_PODMAN_NO_CGROUP") == "1" {
		if items[0].Usage != nil || feed.measurementErr == nil {
			t.Fatal("expected unavailable stats")
		}
	} else if feed.measurementErr != nil || items[0].Usage == nil {
		t.Fatalf("missing stats: %v", feed.measurementErr)
	}
	work := ContainerLog{UID: items[0].ID, Started: *items[0].Started, Lines: 10}
	lines, err := dockerDiagnosticLines(ctx, client, base, feed.source, work)
	if err != nil || len(lines) != 1 || lines[0].Code != "startup" {
		t.Fatalf("log projection: %v %v", lines, err)
	}
	denied := feed.source
	denied.Projects = []string{"unrelated"}
	if _, err := dockerDiagnosticLines(ctx, client, base, denied, work); err == nil {
		t.Fatal("foreign project")
	}
	feed.source.EngineID = strings.Repeat("0", 64)
	if _, err := feed.observe(ctx, client, base); err == nil {
		t.Fatal("engine mismatch")
	}
}
