package apitest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestLivePodmanMonitorPipeline(t *testing.T) {
	fixture := os.Getenv("CLOUD_MANAGER_LIVE_PODMAN_PROFILE")
	if fixture == "" {
		t.Skip("requires rootless Podman and PostgreSQL")
	}
	if os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL") == "" {
		t.Fatal("missing integration database")
	}
	db := dbtest.Open(t)
	actors := seedDiagnostics(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, actors)
	verifyNotifications := watchPodmanNotifications(t, db, send)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"mac","agent":"agent"}`, 201, nil)
	server := httptest.NewTLSServer(api)
	defer server.Close()
	assertLiveContainerMonitor(t, db, server, actors["agent"], send, fixture, "container_sources", "podman", true)
	verifyNotifications()
}

func assertLiveContainerMonitor(t *testing.T, db *sql.DB, server *httptest.Server, token string,
	send func(string, string, string, string, int, any) string, fixture, section, runtime string, logs bool) {
	t.Helper()
	if fixture == "" {
		return
	}
	raw, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]json.RawMessage
	var configured []struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(config[section], &configured); err != nil || len(configured) != 1 {
		t.Fatal("live fixture needs one uniquely named container runtime")
	}
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	profile := filepath.Join(dir, "profile.json")
	if err := os.WriteFile(tokenFile, []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	encodedPath, err := json.Marshal(tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	config["token_file"] = encodedPath
	body, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profile, body, 0600); err != nil {
		t.Fatal(err)
	}

	alertCheck := runtime == "containerd" && os.Getenv("CLOUD_MANAGER_LIVE_CONTAINERD_ALERT") == "1" || runtime == "podman"
	timeout := 45 * time.Second
	if alertCheck {
		timeout = 190 * time.Second
	}
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	agent := make(chan error, 1)
	go func() {
		agent <- localruntime.Run(ctx, []string{"watch", "tenant", "project", "mac", profile}, server.URL, "", nil, io.Discard, server.Client().Transport)
	}()
	defer func() {
		cancel()
		if err := <-agent; !errors.Is(err, context.Canceled) {
			t.Errorf("unexpected connector exit: %v", err)
		}
	}()
	wait := func(condition string, check func() bool) {
		t.Helper()
		for !check() {
			select {
			case <-ctx.Done():
				t.Fatalf("waiting for live %s %s: %v", runtime, condition, ctx.Err())
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
	name := configured[0].Name
	const project = "/v1/tenants/tenant/projects/project"
	wait("monitoring source", func() bool {
		var sources localruntime.ContainerSourcePage
		send("GET", project+"/container-monitor/sources?connector=mac", "viewer", "", 200, &sources)
		for _, source := range sources.Items {
			if source.Engine == name && source.Status == "current" && source.Runtime == runtime &&
				source.Namespace == configured[0].Namespace && (!logs || source.Logs) {
				return true
			}
		}
		return false
	})
	base := project + "/local-connectors/mac/container-monitor/" + name
	path := base + "/containers"
	var page localruntime.ContainerPage
	send("GET", path, "viewer", "", 200, &page)
	if page.Total != 2 || len(page.Items) != 2 || page.Measured != 2 {
		t.Fatalf("live report did not expose both containers and their metrics: %+v", page)
	}
	for _, item := range page.Items {
		wait("CPU and memory history for "+item.Name, func() bool {
			var history localruntime.ContainerSeries
			send("GET", base+"/series?uid="+item.ID, "viewer", "", 200, &history)
			for _, point := range history.Points {
				if point.CPU != nil && point.Memory != nil {
					if runtime == "podman" {
						if point.RX == nil || point.TX == nil || *point.Memory <= 0 || *point.CPU <= 0 {
							continue
						}
						t.Logf("%s cpu_milli=%d memory_bytes=%d rx=%d tx=%d", item.Name, *point.CPU, *point.Memory, *point.RX, *point.TX)
					}
					return true
				}
			}
			return false
		})
	}
	if !logs {
		return
	}
	logPath := path + "/" + page.Items[0].ID + "/logs"
	var record localruntime.ContainerLog
	send("POST", logPath, "admin", "{}", 201, &record)
	wait("diagnostic receipt", func() bool {
		send("GET", logPath+"/"+record.ID, "admin", "", 200, &record)
		return record.Status == "ready" || record.Status == "unavailable"
	})
	if record.Status != "ready" || len(record.Result) == 0 || record.Result[0].Code != "startup" {
		t.Fatalf("live %s receipt did not return safe startup diagnostics: %+v", runtime, record)
	}
	if alertCheck {
		assertLiveContainerAlert(t, ctx, db, send, runtime, name, page)
	}
}
