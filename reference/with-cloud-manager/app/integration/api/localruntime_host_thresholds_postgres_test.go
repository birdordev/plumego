package apitest

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"

	dbutil "github.com/birdordev/plumego/store/db"
)

func TestAcceptanceLinuxHostThresholds(t *testing.T) {
	db, ctx := dbtest.Open(t), t.Context()
	if err := cloudapp.MigrateCloudManagerSchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	const root = "/v1/tenants/tenant/projects/project"
	const catalog = root + "/alert-rule-sources/linux-hosts"
	const rules = root + "/local-connectors/field/host-threshold-rules"
	send := func(method, target, actor, body string, status int, out any) {
		t.Helper()
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+tokens[actor])
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s got %d, want %d: %s", method, target, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_local_connectors (tenant_id,project_id,connector_id,agent_id)
		VALUES ('tenant','project','field','agent');
		INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash,include_alerts)
		VALUES ('host-test','tenant','project',decode(repeat('1122',16),'hex'),true)`)
	seed := func(count int, cpu, memory int64, resource, filesystems string) {
		t.Helper()
		if err := dbutil.WithTransaction(ctx, db, nil, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, "DELETE FROM cmp_local_host_samples WHERE connector_id='field'"); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO cmp_local_host_samples
				(tenant_id,project_id,connector_id,resource_id,minute,measured_at,cpu_milli,memory_bytes,details)
				SELECT 'tenant','project','field',$1,m,m,$2,$3,$4::jsonb
				FROM generate_series(1,$5::integer) i
				CROSS JOIN LATERAL (SELECT date_trunc('minute',transaction_timestamp())-i*interval '1 minute' AS m) clock`,
				resource, cpu, memory, filesystems, count)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	const host = "linux/host-1"
	const diskHigh = `{"filesystems":{"root":{"used_bytes":90,"total_bytes":100},"zero":{"used_bytes":0,"total_bytes":0}}}`
	const diskLow = `{"filesystems":{"root":{"used_bytes":10,"total_bytes":100}}}`
	seed(1, 1000, 1024*1048576, host, diskHigh)
	var page struct {
		Items []struct {
			Connector, Resource string
			Configured, Enabled int
		}
		Next string
	}
	send("GET", catalog, "viewer", "", http.StatusForbidden, nil)
	send("GET", catalog+"?after=field&after=field", "admin", "", http.StatusBadRequest, nil)
	send("GET", catalog, "admin", "", http.StatusOK, &page)
	if len(page.Items) != 1 || page.Items[0].Resource != host || page.Items[0].Connector != "field" {
		t.Fatalf("unexpected Linux threshold sources: %+v", page)
	}
	send("GET", catalog+"?after=field", "admin", "", http.StatusOK, &page)
	if len(page.Items) != 0 {
		t.Fatalf("cursor did not advance: %+v", page)
	}
	input := func(resource string, revision, threshold int, enabled bool) string {
		return fmt.Sprintf(`{"resource":%q,"after":%d,"enabled":%t,"window_minutes":2,"threshold":%d}`, resource, revision, enabled, threshold)
	}
	send("PUT", rules+"/cpu_milli", "viewer", input(host, 0, 1000, true), http.StatusForbidden, nil)
	send("PUT", rules+"/cpu_milli", "admin", input("other-host", 0, 1000, true), http.StatusConflict, nil)
	send("PUT", rules+"/filesystem_bp", "admin", input(host, 0, 10001, true), http.StatusBadRequest, nil)
	for metric, threshold := range map[string]int{"cpu_milli": 1000, "memory_mib": 1024, "filesystem_bp": 9000} {
		var rule localruntime.HostThresholdRule
		send("PUT", rules+"/"+metric, "admin", input(host, 0, threshold, true), http.StatusOK, &rule)
		if rule.Resource != host || rule.Revision != 1 || !rule.Enabled {
			t.Fatalf("unexpected saved rule: %+v", rule)
		}
	}
	send("PUT", rules+"/cpu_milli", "admin", input(host, 0, 1000, true), http.StatusConflict, nil)
	send("GET", catalog, "admin", "", http.StatusOK, &page)
	if len(page.Items) != 1 || page.Items[0].Configured != 3 || page.Items[0].Enabled != 3 {
		t.Fatalf("rule counts did not update: %+v", page)
	}
	evaluate := func(opened, aligned, ended int) {
		t.Helper()
		if err := dbutil.WithTransaction(ctx, db, nil, func(tx *sql.Tx) error {
			return alertservice.EvaluateProjectAlerts(ctx, tx, "tenant", "project")
		}); err != nil {
			t.Fatal(err)
		}
		var result alerts.Page
		send("GET", root+"/alerts?rule=linux_host_threshold&status=all", "viewer", "", http.StatusOK, &result)
		counts := make(map[string]int)
		for _, alert := range result.Items {
			if !strings.HasPrefix(alert.SubjectID, "field/"+host+"/") {
				t.Fatalf("unexpected alert identity: %+v", alert)
			}
			if alert.Status == "open" {
				counts["open"]++
			} else {
				counts[alert.ResolutionReason]++
			}
		}
		if counts["open"] != opened || counts["aligned"] != aligned || counts["monitoring_ended"] != ended || len(result.Items) != opened+aligned+ended {
			t.Fatalf("unexpected alert lifecycle counts: %+v", counts)
		}
	}
	evaluate(0, 0, 0)
	seed(2, 1000, 1024*1048576, host, diskHigh)
	exec(`UPDATE cmp_local_host_samples
		SET measured_at=(SELECT min(measured_at) FROM cmp_local_host_samples WHERE connector_id='field')
		WHERE connector_id='field'`)
	evaluate(0, 0, 0)
	seed(2, 1000, 1024*1048576, host, diskHigh)
	evaluate(3, 0, 0)
	evaluate(3, 0, 0)
	seed(2, 0, 0, host, `{}`)
	evaluate(1, 2, 0)
	seed(1, 0, 0, host, diskLow)
	evaluate(1, 2, 0)
	seed(2, 0, 0, host, diskLow)
	evaluate(0, 3, 0)
	seed(2, 1000, 1024*1048576, host, diskHigh)
	evaluate(3, 3, 0)
	send("PUT", rules+"/cpu_milli", "admin", input(host, 1, 1000, false), http.StatusOK, nil)
	evaluate(2, 3, 1)
	seed(2, 1000, 1024*1048576, "replacement", diskHigh)
	evaluate(0, 3, 3)
	send("PUT", rules+"/memory_mib", "admin", input(host, 1, 1024, true), http.StatusConflict, nil)
	var opened, resolved int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE event_type='project.alert.opened'),
		count(*) FILTER (WHERE event_type='project.alert.resolved') FROM cmp_operation_event_outbox
		WHERE sink_id='host-test'`).Scan(&opened, &resolved); err != nil || opened != 6 || resolved != 6 {
		t.Fatalf("unexpected notification ledger: opened=%d resolved=%d err=%v", opened, resolved, err)
	}
}
