package cloudtest

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

func TestAcceptanceRedfishInventoryReadBudget(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	seedInventoryProviderProject(t, db)
	const uuid = "6dfa9bd0-98bf-49a1-ad93-a98567937e16"
	profile := redfish.Config{Site: "site-a", UUID: uuid, User: "reader", Password: "fixture-secret"}
	const systems = "/redfish/v1/Systems"
	task := prepareSiteBudgetTask(t, db, provider.Redfish, profile.Site, profile.Identity(), provider.BareMetal)
	var requests atomic.Int32
	var blockAfterFirst atomic.Bool
	var throttleSecond atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		root := r.URL.Path == "/redfish/v1/"
		user, password, authenticated := r.BasicAuth()
		if r.Method != http.MethodGet || root == authenticated || (authenticated && (user != profile.User || password != profile.Password)) {
			t.Error("unexpected Redfish credentials or method")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		var body string
		switch r.URL.RequestURI() {
		case "/redfish/v1/":
			body = `{"UUID":"` + uuid + `","Systems":{"@odata.id":"` + systems + `"}}`
		case systems:
			body = `{"Members@odata.count":2,"Members":[{"@odata.id":"` + systems + `/one"}],"Members@odata.nextLink":"` + systems + `?page=2"}`
		case systems + "?page=2":
			if throttleSecond.Load() {
				w.Header().Set("Retry-After", "75")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			body = `{"Members@odata.count":2,"Members":[{"@odata.id":"` + systems + `/two"}]}`
		case systems + "/one":
			if blockAfterFirst.Load() {
				if _, err := db.ExecContext(r.Context(), `UPDATE cmp_inventory_read_budgets
					SET next_at=clock_timestamp()+interval '1 hour'`); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
			}
			body = `{"@odata.id":"` + systems + `/one","UUID":"10101010-2121-4343-8282-545454545454","Name":"Node One","SystemType":"Physical"}`
		case systems + "/two":
			body = `{"@odata.id":"` + systems + `/two","UUID":"20202020-3131-4444-8383-656565656565","Name":"Node Two","SystemType":"Physical"}`
		default:
			t.Error("unexpected Redfish inventory path")
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	profile.Endpoint = server.URL
	path := writeSiteBudgetProfile(t, cloud.RedfishProfile{Ref: task.CredentialRef, CredentialRevision: task.CredentialRevision, Config: profile})
	execute := cloud.InventoryScheduleExecutor(db, map[string]string{task.CredentialRef: path}, server.Client().Transport)
	if _, err := execute(ctx, task); err != nil {
		t.Fatal(err)
	}
	baseline := readHybridInventoryState(t, db, task.Key).completed
	setSiteReadBudgets(t, db, task.Provider, profile.Identity())
	before := requests.Load()
	_, err := execute(ctx, task)
	assertSiteReadDeferred(t, err)
	if requests.Load() != before {
		t.Fatal("Redfish service root was requested without identity capacity")
	}

	execFreshness(t, db, `UPDATE cmp_cloud_read_budgets SET next_at='-infinity'`)
	blockAfterFirst.Store(true)
	_, err = execute(ctx, task)
	assertSiteReadDeferred(t, err)
	if requests.Load()-before != 3 {
		t.Fatalf("deferred Redfish round read beyond the first collection member: %d calls", requests.Load()-before)
	}
	assertSiteInventoryUnchanged(t, db, task.Key, baseline, 2)

	blockAfterFirst.Store(false)
	throttleSecond.Store(true)
	execFreshness(t, db, `UPDATE cmp_inventory_read_budgets SET next_at='-infinity';
		UPDATE cmp_cloud_read_budgets SET next_at='-infinity'`)
	_, err = execute(ctx, task)
	var failure *provider.Failure
	if !errors.As(err, &failure) || failure.Kind != provider.Throttled || failure.RetryAfter != 75*time.Second {
		t.Fatalf("second Redfish page did not carry remote throttle: %v", err)
	}
	assertSiteInventoryUnchanged(t, db, task.Key, baseline, 2)

	throttleSecond.Store(false)
	execFreshness(t, db, `UPDATE cmp_inventory_read_budgets SET next_at='-infinity';
		UPDATE cmp_cloud_read_budgets SET next_at='-infinity'`)
	if _, err := execute(ctx, task); err != nil {
		t.Fatal(err)
	}
	recovered := readHybridInventoryState(t, db, task.Key)
	if recovered.objects != 2 || recovered.missingOrRemoved != 0 || !recovered.completed.After(baseline) {
		t.Fatalf("Redfish did not publish the full snapshot after recovery: %+v", recovered)
	}
}
