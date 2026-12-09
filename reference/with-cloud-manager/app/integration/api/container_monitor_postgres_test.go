package apitest

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
)

func assertContainerMonitor(t *testing.T, send func(string, string, string, string, int, any) string) {
	t.Helper()
	const project = "/v1/tenants/tenant/projects/project"
	const base = project + "/local-connectors/mac/container-monitor"
	scope := base + "/colima"
	memory := int64(33554432)
	at := time.Now().UTC().Add(-10 * time.Second).Truncate(time.Microsecond)
	created := at.Add(-time.Minute)
	old := localruntime.MonitoredContainer{ID: strings.Repeat("a", 64), Name: "web", Project: "shop", Service: "web",
		State: "running", Health: "healthy", Created: created, Started: &created, Usage: &localruntime.ContainerSample{At: at, Memory: &memory}}
	docker := localruntime.MonitoredContainer{ID: strings.Repeat("b", 64), Name: "debug", State: "exited", Health: "none", Created: created}
	items := []localruntime.MonitoredContainer{old, docker}
	report := localruntime.ContainerReport{At: at, Identity: strings.Repeat("1", 64), Colima: "dev", Containers: &items}
	post := func(path, actor string, value localruntime.ContainerReport, status int) {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		send("PUT", path+"/observation", actor, string(raw), status, nil)
	}
	post(scope, "viewer", report, 403)
	post(scope, "agent", report, 200)
	post(scope, "agent", report, 200)
	send("GET", scope+"/containers", "outsider", "", 403, nil)
	var sources localruntime.ContainerSourcePage
	send("GET", project+"/container-monitor/sources?connector=mac", "viewer", "", 200, &sources)
	if len(sources.Items) != 1 || sources.Items[0].Colima != "dev" || sources.Items[0].Status != "current" {
		t.Fatalf("unexpected sources: %+v", sources)
	}
	var containers localruntime.ContainerPage
	send("GET", scope+"/containers?compose_project=_standalone", "viewer", "", 200, &containers)
	if containers.Total != 1 || len(containers.Items) != 1 || containers.Items[0].ID != docker.ID {
		t.Fatalf("wrong standalone filtering: %+v", containers)
	}
	send("GET", scope+"/containers?compose_project=shop", "viewer", "", 200, &containers)
	if containers.Total != 1 || containers.Measured != 1 || containers.Usage == nil || *containers.Usage.Memory != memory {
		t.Fatalf("wrong Compose usage: %+v", containers)
	}
	var history localruntime.ContainerSeries
	send("GET", scope+"/series?window=15m&uid="+old.ID, "viewer", "", 200, &history)
	if len(history.Points) != 1 || *history.Points[0].Memory != memory {
		t.Fatalf("wrong first container history: %+v", history)
	}
	changed := report
	changed.Identity = strings.Repeat("2", 64)
	post(scope, "agent", changed, 409)
	offline := report
	offline.At = report.At.Add(time.Second)
	offline.Containers = nil
	post(scope, "agent", offline, 200)
	post(scope, "agent", report, 409)
	containers = localruntime.ContainerPage{}
	send("GET", scope+"/containers", "viewer", "", 200, &containers)
	if containers.Source.Status != "unavailable" || containers.Total != 2 || containers.Usage != nil {
		t.Fatalf("outage replaced evidence or advertised usage: %+v", containers)
	}
	replacement := old
	replacement.ID = strings.Repeat("c", 64)
	replacement.Usage = nil
	next := report
	next.At = offline.At.Add(time.Second)
	nextItems := []localruntime.MonitoredContainer{replacement, docker}
	next.Containers = &nextItems
	post(scope, "agent", next, 200)
	send("GET", scope+"/containers/"+old.ID, "viewer", "", 404, nil)
	send("GET", scope+"/containers/"+replacement.ID, "viewer", "", 200, nil)
	send("GET", scope+"/series?uid="+replacement.ID, "viewer", "", 200, &history)
	if len(history.Points) != 0 {
		t.Fatalf("replacement inherited old history: %+v", history)
	}
	var events []localruntime.ContainerEvent
	send("GET", scope+"/containers/"+old.ID+"/events", "viewer", "", 200, &events)
	if len(events) != 2 || events[0].Code != "removed" || events[1].Code != "discovered" {
		t.Fatalf("missing immutable lifecycle: %+v", events)
	}
	other := report
	other.Colima = ""
	other.Identity = strings.Repeat("3", 64)
	post(base+"/linux", "agent", other, 200)
	send("GET", base+"/linux/containers/"+replacement.ID, "viewer", "", 404, nil)
}
