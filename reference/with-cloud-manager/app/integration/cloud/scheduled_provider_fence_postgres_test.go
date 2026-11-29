package cloudtest

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/openstack"
)

func TestAcceptanceScheduledOpenStackInventoryFence(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	seedInventoryProviderProject(t, db)
	const ref = "fixture/openstack-read"
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,credential_ref)
		VALUES ('tenant','openstack','project','openstack',$1)`, ref); err != nil {
		t.Fatal(err)
	}
	var scheduleID atomic.Int64
	var authRequests, firstReads, secondReads atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v3/auth/tokens", func(w http.ResponseWriter, r *http.Request) {
		authRequests.Add(1)
		w.Header().Set("X-Subject-Token", "fixture-token")
		w.WriteHeader(http.StatusCreated)
		if _, err := fmt.Fprintf(w, `{"token":{"project":{"id":"project"},"catalog":[
			{"type":"compute","endpoints":[{"region_id":"RegionOne","interface":"public","url":%q}]}
		]}}`, "https://"+r.Host+"/compute/v2.1"); err != nil {
			t.Error(err)
		}
	})
	mux.HandleFunc("GET /compute/v2.1/servers/detail", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Auth-Token") != "fixture-token" {
			t.Error("inventory request did not use the verified OpenStack token")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body := `{"servers":[{"id":"first"}],"servers_links":[{"rel":"next","href":"?marker=first&limit=200"}]}`
		switch r.URL.Query().Get("marker") {
		case "":
			firstReads.Add(1)
		case "first":
			if secondReads.Add(1) == 1 {
				if _, err := db.ExecContext(r.Context(), `UPDATE cmp_inventory_schedules
					SET enabled=false, fence=fence+1, lease_until=NULL WHERE schedule_id=$1`, scheduleID.Load()); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
			}
			body = `{"servers":[{"id":"second"}]}`
		default:
			t.Error("unexpected OpenStack inventory cursor")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if _, err := fmt.Fprint(w, body); err != nil {
			t.Error(err)
		}
	})
	server := httptest.NewTLSServer(mux)
	defer server.Close()
	profile, err := json.Marshal(cloud.OpenStackProfile{Ref: ref, Config: openstack.Config{
		Site: "site", Project: "project", IdentityURL: server.URL + "/v3", EndpointOrigins: []string{server.URL},
		ApplicationID: "fixture-id", Secret: "fixture-secret",
	}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "openstack.json")
	if err := os.WriteFile(path, profile, 0600); err != nil {
		t.Fatal(err)
	}
	if err := cloud.RunOpenStack(ctx, db, []string{"verify-openstack", "tenant", "openstack"}, path, server.Client()); err != nil {
		t.Fatal(err)
	}
	binding, err := identity.NewStore(db).CloudAccountBinding(ctx, "tenant", "openstack")
	if err != nil {
		t.Fatal(err)
	}
	task := controller.Task{
		Provider: openstack.Name, CredentialRef: ref, CredentialRevision: binding.Revision, ScheduleKind: string(provider.Instance),
		Key: inventory.Key{Tenant: "tenant", Account: "openstack", Region: "RegionOne", Kind: provider.Instance},
	}
	if err := db.QueryRowContext(ctx, `INSERT INTO cmp_inventory_schedules
		(tenant_id,account_id,region,kind,interval_seconds,fence,lease_until)
		VALUES ('tenant','openstack','RegionOne','instance',300,1,now()+interval '5 minutes')
		RETURNING schedule_id,fence`).Scan(&task.Lease.ID, &task.Lease.Fence); err != nil {
		t.Fatal(err)
	}
	scheduleID.Store(task.Lease.ID)
	execute := cloud.InventoryScheduleExecutor(db, map[string]string{ref: path}, server.Client().Transport)
	outdated := task
	outdated.CredentialRevision--
	if _, err := execute(ctx, outdated); !errors.Is(err, inventory.ErrStale) || authRequests.Load() != 1 {
		t.Fatalf("obsolete credential generation opened a provider session: requests=%d err=%v", authRequests.Load(), err)
	}
	if _, err := execute(ctx, task); !errors.Is(err, inventory.ErrStale) {
		t.Fatalf("obsolete schedule published its returning page: %v", err)
	}
	assertOpenStackScheduleCheckpoint(t, db, 1, false)
	if err := db.QueryRowContext(ctx, `UPDATE cmp_inventory_schedules SET enabled=true, fence=fence+1,
		lease_until=now()+interval '5 minutes' WHERE schedule_id=$1 RETURNING fence`, task.Lease.ID).Scan(&task.Lease.Fence); err != nil {
		t.Fatal(err)
	}
	if _, err := execute(ctx, task); err != nil {
		t.Fatalf("current schedule could not recover: %v", err)
	}
	assertOpenStackScheduleCheckpoint(t, db, 2, true)
	if firstReads.Load() != 1 || secondReads.Load() != 2 {
		t.Fatalf("recovery did not resume the committed cursor: first=%d second=%d", firstReads.Load(), secondReads.Load())
	}
}

func assertOpenStackScheduleCheckpoint(t *testing.T, db *sql.DB, wantObjects int, wantComplete bool) {
	t.Helper()
	var objects int
	var complete bool
	if err := db.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM cmp_inventory_objects WHERE scope_id=s.scope_id), completed_at IS NOT NULL
		FROM cmp_inventory_scopes s WHERE (tenant_id,account_id,region,kind)=('tenant','openstack','RegionOne','instance')`).
		Scan(&objects, &complete); err != nil || objects != wantObjects || complete != wantComplete {
		t.Fatalf("inventory checkpoint objects=%d complete=%v: %v", objects, complete, err)
	}
}
