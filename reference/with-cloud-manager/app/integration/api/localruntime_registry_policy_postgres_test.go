package apitest

import (
	"fmt"
	"strings"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

const registryPolicyObservation = `{"sequence":1,"resources":[{"id":"container-registry:team-images","name":"team-images","kind":"container-registry","state":"running","registry":{"authority":"registry.example.test","consumers":[{"runtime":"docker","kind":"engine","name":"engine"},{"runtime":"podman","kind":"compose","name":"site","version":"v1"}]}}]}`

func registryPolicyChange(revision int, paused bool) string {
	return fmt.Sprintf(`{"registry":"registry.example.test","paused":%t,"revision":%d}`, paused, revision)
}

func TestRegistryPolicyObservationRevisionAndPermissions(t *testing.T) {
	db := dbtest.Open(t)
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	actors := seedWorkspaceEditActors(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, actors)
	const site = "/v1/tenants/tenant/projects/project/local-connectors/site"
	const settings = site + "/registry-settings"
	send("POST", strings.TrimSuffix(site, "/site"), "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	send("PUT", site+"/observation", "agent", strings.Replace(registryPolicyObservation, `"authority":`, `"credential_file":"fixture-path","authority":`, 1), 400, nil)
	send("PUT", site+"/observation", "agent", registryPolicyObservation, 200, nil)
	send("GET", strings.Replace(settings, "/projects/project/", "/projects/another/", 1), "viewer", "", 403, nil)
	send("PUT", settings, "viewer", registryPolicyChange(0, true), 403, nil)
	send("PUT", settings, "reviewer", registryPolicyChange(0, true), 403, nil)
	send("PUT", settings, "agent", registryPolicyChange(0, true), 403, nil)
	send("PUT", settings, "admin", `{"registry":"registry.example.test","revision":0}`, 400, nil)
	send("PUT", settings, "admin", `{"registry":"registry.example.test","paused":true,"revision":0,"credential_file":"hint"}`, 400, nil)
	send("PUT", settings, "admin", `{"registry":"unknown.example.test","paused":true,"revision":0}`, 409, nil)
	assertRegistryPolicy(t, send, settings, 0, false)
	send("PUT", settings, "admin", registryPolicyChange(0, true), 200, nil)
	assertRegistryPolicy(t, send, settings, 1, true)
	send("PUT", settings, "admin", registryPolicyChange(0, false), 409, nil)
	send("PUT", settings, "admin", registryPolicyChange(1, true), 200, nil)
	assertRegistryPolicy(t, send, settings, 1, true)
	send("PUT", site+"/observation", "agent", `{"sequence":2,"resources":[]}`, 200, nil)
	// 已暂停的地址在站点撤下配置后仍可恢复，之后不能对未登记的地址创建暂停。
	send("PUT", settings, "admin", registryPolicyChange(1, false), 200, nil)
	send("PUT", settings, "admin", registryPolicyChange(2, true), 409, nil)
	var changes int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_audit
		WHERE subject_id='site/registry.example.test' AND action IN ('local_registry_pulls_paused','local_registry_pulls_resumed')`).Scan(&changes); err != nil {
		t.Fatal(err)
	}
	if changes != 2 {
		t.Fatalf("expected two authoritative registry policy audit entries, got %d", changes)
	}
}

func assertRegistryPolicy(t *testing.T, send diagnosticSend, target string, revision int, paused bool) {
	t.Helper()
	var got struct {
		Revision int
		Paused   []string
		Profiles []struct {
			Authority string
			Ready     bool
			Consumers []map[string]string
		}
	}
	send("GET", target, "viewer", "", 200, &got)
	if got.Revision != revision || (len(got.Paused) != 0) != paused || len(got.Profiles) != 1 ||
		!got.Profiles[0].Ready || got.Profiles[0].Authority != "registry.example.test" || len(got.Profiles[0].Consumers) != 2 {
		t.Fatalf("unexpected registry policy view: %+v", got)
	}
}
