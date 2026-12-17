package localruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/kiri"
)

func TestKiriEngineBinding(t *testing.T) {
	var phase, samples atomic.Int32
	id := strings.Repeat("a", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("unexpected write")
			w.WriteHeader(405)
			return
		}
		var data any
		switch r.URL.Path {
		case "/info":
			data = map[string]any{"ID": "kiri", "DefaultRuntime": "kiri", "OperatingSystem": "Kiri", "OSType": "linux", "KiriVersion": "0.3.3", "KiriAgentMemory": 1234, "KiriVmAwake": true}
		case "/version":
			data = map[string]any{"Components": []map[string]string{{"Name": "Engine"}, {"Name": "Kiri"}}}
		case "/volumes/" + kiri.MarkerName:
			nonce, version := strings.Repeat("c", 64), "0.3.3"
			switch phase.Load() {
			case 0:
				http.NotFound(w, r)
				return
			case 2:
				version = "0.3.2"
			case 3:
				nonce = strings.Repeat("d", 64)
			case 4:
				nonce = "bad"
			}
			data = map[string]any{"Name": kiri.MarkerName, "Scope": "local", "Driver": "local", "CreatedAt": "2026-01-01T00:00:00Z", "Labels": map[string]string{"dev.plumego.kiri.instance": nonce, "dev.plumego.kiri.limits": version}}
		case "/containers/json":
			if r.URL.Query().Get("filters") == "" {
				data = []dockerContainer{{ID: id, Names: []string{"/machine-dev"}, Labels: map[string]string{"dev.kiri.machine": "dev"}, State: "running"}, {ID: id, Names: []string{"/machine-hidden"}, Labels: map[string]string{"dev.kiri.machine": "hidden"}}, {ID: strings.Repeat("e", 64), Names: []string{"/kiri-k8s"}, Labels: map[string]string{"dev.kiri.k8s": "1"}, State: "running"}}
				break
			}
			data = []dockerContainer{{ID: id, State: "running", Labels: map[string]string{projectLabel: "demo", serviceLabel: "web"}}}
		case "/networks":
			data = []dockerObject{}
		case "/volumes":
			data = map[string]any{"Volumes": []dockerObject{}}
		case "/containers/" + id + "/json":
			data = map[string]any{"Id": id, "State": map[string]string{"StartedAt": "2026-01-01T00:00:00Z"}}
		case "/containers/" + id + "/stats":
			if r.URL.Query().Get("one-shot") != "true" {
				t.Error("expected one-shot")
			}
			n := samples.Add(1)
			data = map[string]any{"read": fmt.Sprintf("2026-01-02T00:00:0%dZ", n), "cpu_stats": map[string]any{"cpu_usage": map[string]int32{"total_usage": n * 100}, "system_cpu_usage": n * 1000, "online_cpus": 2}, "memory_stats": map[string]int{"usage": 512}}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if err := json.NewEncoder(w).Encode(data); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}}
	defer client.CloseIdleConnections()
	ctx := t.Context()
	if _, err := runtimeIdentity(ctx, client, "docker"); err == nil {
		t.Fatal("missing marker accepted")
	}
	phase.Store(1)
	engine, err := runtimeIdentity(ctx, client, "docker")
	if err != nil || !strings.HasPrefix(engine, kiri.Prefix) {
		t.Fatal(engine, err)
	}
	cfg := dockerSource{Runtime: "docker", Name: "dev", EngineID: engine, Projects: []string{"demo"}, CollectStats: true, Monitor: true, Containers: []string{"machine-dev", "kiri-k8s"}}
	items, err := readDocker(ctx, client, "http://docker", cfg)
	if err != nil || len(items) != 4 || items[0].Kiri == nil || items[0].Kiri.AgentBytes != 1234 || len(items[0].Kiri.Environments) != 2 || items[0].Kiri.Environments[1].Kind != "k3s" || !(Report{Sequence: 1, Resources: &items}).valid() {
		t.Fatal(items, err)
	}
	if u := items[1].Utilization; u == nil || u.CPUMilli != 200 || u.MemoryBytes != 512 {
		t.Fatal(u)
	}
	plan := ComposeProfile{Runtime: "docker", EngineID: engine}
	lifecycle := containerLifecycle{ContainerLifecycleProfile: ContainerLifecycleProfile{Runtime: "docker", EngineID: engine, Limits: ContainerResourceLimits{CPUMillis: 500, MemoryMiB: 128}}, client: client}
	if !plan.matchesEngine(ctx, client) || lifecycle.verifyEngine(ctx) != nil {
		t.Fatal("valid binding rejected")
	}
	phase.Store(2)
	if lifecycle.verifyEngine(ctx) == nil {
		t.Fatal("stale probe accepted")
	}
	for _, n := range []int32{3, 4, 0} {
		phase.Store(n)
		if plan.matchesEngine(ctx, client) || lifecycle.verifyEngine(ctx) == nil || cfg.verifyEngine(ctx, client, "http://docker") == nil {
			t.Fatal("replaced or invalid marker accepted")
		}
	}
}

func TestLiveKiriBinding(t *testing.T) {
	socket, expected := os.Getenv("CMP_TEST_KIRI_SOCKET"), os.Getenv("CMP_TEST_KIRI_ID")
	if socket == "" && expected == "" {
		t.Skip("未配置 Kiri 实例")
	}
	actual, err := NativeEngineIdentity(t.Context(), "kiri", socket)
	if err != nil || actual != expected {
		t.Fatal("Kiri 实例绑定不匹配", err)
	}
	c, closeClient, err := localDockerClient(socket)
	if err != nil {
		t.Fatal(err)
	}
	defer closeClient()
	items, err := readDocker(t.Context(), c, "http://docker", dockerSource{Name: "kiri", EngineID: expected, Projects: []string{"kiri-test"}, CollectStats: true})
	if err != nil || len(items) == 0 || items[0].Kiri == nil || !(Report{Sequence: 1, Resources: &items}).valid() {
		t.Fatal("Kiri 盘点失败", err)
	}
}
