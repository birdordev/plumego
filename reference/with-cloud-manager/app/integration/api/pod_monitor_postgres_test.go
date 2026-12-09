package apitest

import (
	"encoding/json"
	"testing"

	"with-cloud-manager/app/podmonitor"
)

func assertPodMonitorScopes(t *testing.T, send func(string, string, string, string, int, any) string) {
	t.Helper()
	const base = "/v1/tenants/tenant/projects/project/pod-monitor"
	const byNamespace = base + "/clusters/verified-cluster/namespaces/app"
	const binding = `{"cluster":"verified-cluster","namespace":"app","site":"dev","connector":"mac"}`
	send("POST", base+"/scopes", "viewer", binding, 403, nil)
	send("POST", base+"/scopes", "admin", binding, 201, nil)
	send("POST", byNamespace+"/reports", "viewer", `{"id":"first"}`, 403, nil)
	var generation podmonitor.Cursor
	send("POST", byNamespace+"/reports", "agent", `{"id":"first"}`, 200, &generation)
	if generation.Generation != 1 || generation.NextPart != 0 {
		t.Fatalf("invalid first generation: %+v", generation)
	}
	post := func(generation, part int, version, uid string, complete bool, code int) {
		t.Helper()
		var pods []json.RawMessage = []json.RawMessage{}
		if uid != "" {
			pods = append(pods, json.RawMessage(`{"uid":"`+uid+`","name":"web","phase":"Running","ready":false,"deleting":false,
				"created_at":"2026-12-09T06:00:00Z","containers":[{"name":"web","ready":false,"state":"waiting",
				"reason":"CrashLoopBackOff","restarts":3}]}`))
		}
		data, err := json.Marshal(map[string]any{"generation": generation, "part": part, "resource_version": version, "complete": complete, "pods": pods})
		if err != nil {
			t.Fatal(err)
		}
		send("PUT", byNamespace+"/reports", "agent", string(data), code, nil)
	}
	post(1, 0, "100", "old-uid", true, 200)
	post(1, 0, "100", "old-uid", true, 200)
	var page podmonitor.Page
	send("GET", byNamespace+"/pods?state=unhealthy", "viewer", "", 200, &page)
	if len(page.Items) != 1 || page.Items[0].UID != "old-uid" || page.Items[0].State != "unhealthy" {
		t.Fatalf("missing unready pod: %+v", page)
	}
	send("GET", byNamespace+"/pods/old-uid", "outsider", "", 403, nil)
	send("GET", base+"/clusters/verified-cluster/namespaces/other/pods", "viewer", "", 404, nil)
	send("POST", byNamespace+"/reports", "agent", `{"id":"second"}`, 200, &generation)
	post(2, 0, "101", "new-uid", false, 200)
	post(2, 1, "102", "", true, 409)
	send("GET", byNamespace+"/pods/old-uid", "viewer", "", 200, nil)
	send("GET", byNamespace+"/pods/new-uid", "viewer", "", 404, nil)
	post(2, 1, "101", "", true, 200)
	send("GET", byNamespace+"/pods/old-uid", "viewer", "", 404, nil)
	send("GET", byNamespace+"/pods/new-uid", "viewer", "", 200, nil)
	post(1, 0, "100", "old-uid", true, 409)
	const delta = `{"generation":2,"previous":"101","resource_version":"103","pods":[],"removed":["new-uid"]}`
	send("PUT", byNamespace+"/delta", "viewer", delta, 403, nil)
	send("PUT", byNamespace+"/delta", "agent", delta, 200, nil)
	send("PUT", byNamespace+"/delta", "agent", delta, 200, nil)
	send("GET", byNamespace+"/pods/new-uid", "viewer", "", 404, nil)
	send("PUT", byNamespace+"/delta", "agent", `{"generation":2,"previous":"101","resource_version":"104","pods":[],"removed":[]}`, 409, nil)

}
