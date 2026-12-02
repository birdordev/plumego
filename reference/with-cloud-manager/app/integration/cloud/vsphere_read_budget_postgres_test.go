package cloudtest

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/vsphere"
)

func TestAcceptanceVSphereInventoryReadBudget(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	seedInventoryProviderProject(t, db)
	remote := "vsphere:" + vCenterFixtureUUID
	task := prepareSiteBudgetTask(t, db, provider.VSphere, "datacenter-7", remote, provider.Instance)
	fixture := &vSphereFixture{}
	var requests atomic.Int32
	var viewAction atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if viewAction.Load() != 0 {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			var input fixtureSOAPRequest
			if xml.Unmarshal(body, &input) != nil {
				t.Error("cannot decode vSphere fixture request")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if input.Body.Call.XMLName.Local == "CreateContainerView" {
				var err error
				switch viewAction.Load() {
				case 1:
					_, err = db.ExecContext(r.Context(), `UPDATE cmp_inventory_read_budgets
						SET next_at=clock_timestamp()+interval '1 hour'`)
				case 2:
					_, err = db.ExecContext(r.Context(), `UPDATE cmp_cloud_accounts
						SET credential_revision=2 WHERE account_id='site'`)
				}
				if err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
			}
		}
		fixture.serve(t, w, r)
	}))
	defer server.Close()
	path := writeSiteBudgetProfile(t, cloud.VSphereProfile{Ref: task.CredentialRef, Config: vsphere.Config{
		Endpoint: server.URL, Username: vSphereFixtureUsername, Password: vSphereFixturePassword,
		VCenterUUID: vCenterFixtureUUID, Datacenters: []string{"datacenter-7"},
	}})
	execute := cloud.InventoryScheduleExecutor(db, map[string]string{task.CredentialRef: path}, server.Client().Transport)
	if _, err := execute(ctx, task); err != nil {
		t.Fatal(err)
	}
	baseline := readHybridInventoryState(t, db, task.Key).completed
	setSiteReadBudgets(t, db, task.Provider, remote)
	before := requests.Load()
	_, err := execute(ctx, task)
	assertSiteReadDeferred(t, err)
	if requests.Load() != before {
		t.Fatal("vCenter was contacted before reserving identity capacity")
	}

	execFreshness(t, db, `UPDATE cmp_cloud_read_budgets SET next_at='-infinity'`)
	viewAction.Store(1)
	_, err = execute(ctx, task)
	assertSiteReadDeferred(t, err)
	// 服务发现、登录、数据中心核验和视图创建后，只允许发送两次清理请求。
	if fixture.logins.Load() != 2 || fixture.logouts.Load() != 2 || fixture.destroyed.Load() != 2 ||
		fixture.continues.Load() != 1 || requests.Load()-before != 6 {
		t.Fatalf("deferred vSphere attempt leaked a session or sent more reads: requests=%d login=%d logout=%d views=%d continuations=%d",
			requests.Load()-before, fixture.logins.Load(), fixture.logouts.Load(), fixture.destroyed.Load(), fixture.continues.Load())
	}
	assertSiteInventoryUnchanged(t, db, task.Key, baseline, 251)

	viewAction.Store(0)
	execFreshness(t, db, `UPDATE cmp_inventory_read_budgets SET next_at='-infinity';
		UPDATE cmp_cloud_read_budgets SET next_at='-infinity'`)
	if _, err := execute(ctx, task); err != nil {
		t.Fatal(err)
	}
	recovered := readHybridInventoryState(t, db, task.Key)
	if recovered.objects != 251 || recovered.missingOrRemoved != 0 || !recovered.completed.After(baseline) {
		t.Fatalf("vSphere did not finish a new snapshot after capacity returned: %+v", recovered)
	}

	execFreshness(t, db, `UPDATE cmp_inventory_read_budgets SET next_at='-infinity';
		UPDATE cmp_cloud_read_budgets SET next_at='-infinity'`)
	viewAction.Store(2)
	before = requests.Load()
	_, err = execute(ctx, task)
	if !errors.Is(err, inventory.ErrStale) || requests.Load()-before != 6 || fixture.logouts.Load() != 4 || fixture.destroyed.Load() != 4 {
		t.Fatalf("rotated credential sent extra reads or leaked cleanup: calls=%d error=%v", requests.Load()-before, err)
	}
	assertSiteInventoryUnchanged(t, db, task.Key, recovered.completed, 251)
}
