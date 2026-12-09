package localruntime

import (
	"os"
	"testing"
	"time"
)

func TestContainerdRuntimeCounters(t *testing.T) {
	for input, bytes := range map[string]int64{"332KiB": 339968, "1.5 GiB ": 1610612736, "0B": 0, "1.5MB": 1500000} {
		result := parseContainerByteSize(input)
		if result == nil || *result != bytes {
			t.Fatalf("incorrect byte size for %q: %v", input, result)
		}
	}
	if parseContainerByteSize("--") != nil || parseContainerCPUPercent("NaN%") != nil {
		t.Fatal("missing metrics should stay missing")
	}
	now := time.Now()
	samples, err := parseContainerdCounters([]byte("s 200 net:[5] 1\nn 200 eth0 780 230\ns 201 net:[5] 0\nn 201 eth0 780 230\ns 202 - 0\ns 203 net:[6] 0\nn 203 eth0 5 6\n"),
		map[int]bool{200: true, 201: true, 202: true, 203: true}, now)
	if err != nil || !samples[200].oom || samples[200].netns != "" || samples[201].netns != "" || samples[202].netns != "" ||
		samples[203].interfaces["eth0"].TX != 6 {
		t.Fatalf("unexpected namespace counters: %+v %v", samples, err)
	}
}

func TestLiveColimaContainerdObservation(t *testing.T) {
	path := os.Getenv("CLOUD_MANAGER_LIVE_CONTAINERD_PROFILE")
	if path == "" {
		t.Skip("set CLOUD_MANAGER_LIVE_CONTAINERD_PROFILE to a prepared Colima containerd fixture")
	}
	config, err := readCollectorConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(config.ContainerdSources) != 1 {
		t.Fatal("expected one configured containerd namespace")
	}
	feed := containerdMonitorFeed{source: config.ContainerdSources[0]}
	first, err := feed.observe(t.Context())
	if err != nil || len(first) != 2 {
		t.Fatalf("initial containerd observation has count=%d: %v", len(first), err)
	}
	time.Sleep(750 * time.Millisecond)
	second, err := feed.observe(t.Context())
	if err != nil || len(second) != 2 {
		t.Fatalf("second containerd observation has count=%d: %v", len(second), err)
	}
	var compose, standalone bool
	for index, item := range second {
		if item.ID != first[index].ID || item.State != "running" || item.Started == nil || item.Usage == nil ||
			item.Usage.CPU == nil || item.Usage.Memory == nil || *item.Usage.Memory == 0 {
			t.Fatalf("containerd container has incomplete evidence: %+v", item)
		}
		if item.Project != "" {
			compose = item.Health == "healthy" && item.Usage.RX != nil && item.Usage.TX != nil
		} else {
			standalone = item.Usage.RX == nil && item.Usage.TX == nil
		}
	}
	if !compose || !standalone {
		t.Fatalf("expected Compose health/network and standalone isolation: %+v", second)
	}
	wrong := feed.source
	wrong.MachineID = "ffffffffffffffffffffffffffffffff"
	mismatched := containerdMonitorFeed{source: wrong}
	if _, err := mismatched.observe(t.Context()); err == nil {
		t.Fatal("accepting a mismatched Colima guest would mix container identity")
	}
}
