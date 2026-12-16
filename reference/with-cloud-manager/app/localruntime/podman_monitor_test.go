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
	first.CPU.CPUUsage.Total = new(uint64(100))
	first.CPU.System = 13342328000
	first.CPU.Online = 2
	first.Networks = map[string]dockerNetworkStats{"eth0": {RX: 100, TX: 50}}
	second := first
	second.Read = at.Add(2 * time.Second)
	second.CPU.CPUUsage.Total = new(uint64(500000100))
	second.CPU.System += 600000000
	second.PreRead = first.Read
	second.Previous = first.CPU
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

func TestPodmanAndDockerCPUBaselines(t *testing.T) {
	// 同一组计数在两个引擎上的系统时间分母不同。
	before, after := uint64(884880000), uint64(996657000)
	span := 2018963407 * time.Nanosecond
	if cpu := podmanMilli(&before, &after, span); cpu == nil || *cpu != 55 {
		t.Fatal("unexpected Podman CPU time")
	}
	first := dockerCPUStats{System: 13342328000, Online: 2}
	first.CPUUsage.Total = &before
	second := dockerCPUStats{System: 13587006000, Online: 2}
	second.CPUUsage.Total = &after
	if cpu := second.milli(first, span); cpu == nil || *cpu != 914 {
		t.Fatal("Docker system time baseline changed")
	}
	first.CPUUsage.Total = nil
	if second.milli(first, span) != nil {
		t.Fatal("missing Docker CPU baseline was measured")
	}
}

func TestPodmanCounterContinuity(t *testing.T) {
	zero, one := uint64(0), uint64(1)
	for _, pair := range [][2]*uint64{{nil, &one}, {&zero, nil}, {&one, &zero}, {&zero, new(^uint64(0))}} {
		if podmanMilli(pair[0], pair[1], time.Second) != nil {
			t.Fatal("missing or invalid counter was measured")
		}
	}
	if v := podmanMilli(&zero, &zero, time.Second); v == nil || *v != 0 {
		t.Fatal("zero counter lost")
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
