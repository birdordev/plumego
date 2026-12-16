package apitest

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceHostServiceRestartAlerts(t *testing.T) {
	t.Parallel()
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
	const project = "/v1/tenants/tenant/projects/project"
	const host = "linux/service-host"
	const rule = diagnosticsSite + "/host-threshold-rules/service_restart_increase"
	const filtered = project + "/alerts?rule=linux_host_detail_threshold&status=all"
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	send("PUT", project+"/alert-notification-groups/restarts", "admin", `{"after":0,"enabled":true,"rules":["linux_host_detail_threshold"]}`, 200, nil)
	send("PUT", project+"/alert-notification-groups/unrelated", "admin", `{"after":0,"enabled":true,"rules":["operation_delayed"]}`, 200, nil)
	diagnosticExec(t, db, `INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash,include_alerts,alert_group_id)
		VALUES ('restart-test','tenant','project',decode(repeat('2111',16),'hex'),true,'restarts'),
		('restart-unrelated','tenant','project',decode(repeat('2112',16),'hex'),true,'unrelated')`)

	seed := func(samples ...json.RawMessage) {
		t.Helper()
		data, err := json.Marshal(samples)
		if err != nil {
			t.Fatal(err)
		}
		err = dbutil.WithTransaction(t.Context(), db, nil, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(t.Context(), `DELETE FROM cmp_local_host_samples WHERE connector_id='site'`); err != nil {
				return err
			}
			_, err := tx.ExecContext(t.Context(), `INSERT INTO cmp_local_host_samples
				(tenant_id,project_id,connector_id,resource_id,minute,measured_at,cpu_milli,memory_bytes,details)
				SELECT 'tenant','project','site',$1,m,m,0,0,snapshot
				FROM jsonb_array_elements($2::jsonb) WITH ORDINALITY AS samples(snapshot,n)
				CROSS JOIN LATERAL (SELECT date_trunc('minute',transaction_timestamp())-
					(jsonb_array_length($2::jsonb)-n+1)*interval '1 minute' AS m) clock
				WHERE snapshot <> 'null'::jsonb`, host, string(data))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	ruleBody := func(after int, threshold int64, enabled bool) string {
		return fmt.Sprintf(`{"resource":%q,"after":%d,"enabled":%t,"window_minutes":2,"threshold":%d}`, host, after, enabled, threshold)
	}
	check := func(open, aligned, ended int) {
		t.Helper()
		var page alerts.Page
		send("GET", filtered, "viewer", "", 200, &page)
		counts := map[string]int{}
		for _, item := range page.Items {
			if item.SubjectID != "site/"+host+"/service_restart_increase" || item.SourceStatus != "service_restart_increase" {
				t.Fatalf("unexpected restart alert: %+v", item)
			}
			if item.Status == "open" {
				counts["open"]++
			} else {
				counts[item.ResolutionReason]++
			}
		}
		if counts["open"] != open || counts["aligned"] != aligned || counts["monitoring_ended"] != ended || len(page.Items) != open+aligned+ended {
			t.Fatalf("wrong restart alert counts: %v, expected %d open, %d recovered and %d ended", counts, open, aligned, ended)
		}
	}
	evaluate := func(open, aligned, ended int) {
		t.Helper()
		if err := dbutil.WithTransaction(t.Context(), db, nil, func(tx *sql.Tx) error {
			return alertservice.EvaluateProjectAlerts(t.Context(), tx, "tenant", "project")
		}); err != nil {
			t.Fatal(err)
		}
		check(open, aligned, ended)
	}

	openDetail := func(threshold uint32, services ...alerts.ServiceRestartCount) alerts.Alert {
		t.Helper()
		var page alerts.Page
		send("GET", project+"/alerts?rule=linux_host_detail_threshold&status=open", "viewer", "", 200, &page)
		if len(page.Items) != 1 || page.Items[0].ServiceRestartEvidence != nil {
			t.Fatalf("expected open alert summary without embedded evidence: %+v", page)
		}
		path := project + "/alerts/" + page.Items[0].ID
		send("GET", path, "", "", 401, nil)
		send("GET", "/v1/tenants/tenant/projects/restricted/alerts/"+page.Items[0].ID, "viewer", "", 403, nil)
		var detail alerts.Alert
		send("GET", path, "viewer", "", 200, &detail)
		proof := detail.ServiceRestartEvidence
		if proof == nil || proof.Threshold != threshold || proof.WindowEnd.Sub(proof.WindowStart) != 2*time.Minute ||
			!proof.WindowEnd.Before(detail.OpenedAt) || !reflect.DeepEqual(proof.Services, services) {
			t.Fatalf("wrong trigger evidence: %+v", proof)
		}
		return detail
	}
	steady := hostRestartSample(7, 4)
	seed(steady, steady, steady)
	send("PUT", rule, "viewer", ruleBody(0, 3, true), 403, nil)
	send("PUT", rule, "admin", ruleBody(0, 1<<32, true), 400, nil)
	var saved localruntime.HostThresholdRule
	send("PUT", rule, "admin", ruleBody(0, 3, true), 200, &saved)
	if saved.Metric != "service_restart_increase" || saved.Revision != 1 {
		t.Fatalf("restart rule not saved: %+v", saved)
	}
	send("PUT", rule, "admin", ruleBody(0, 3, true), 409, nil)
	evaluate(0, 0, 0)
	seed(hostRestartSample(0, 0), hostRestartSample(1, 1), hostRestartSample(2, 2))
	evaluate(0, 0, 0)
	seed(hostRestartSample(0, -1), hostRestartSample(1, -1), hostRestartSample(3, -1))
	evaluate(1, 0, 0)
	first := openDetail(3, alerts.ServiceRestartCount{Name: "worker.service", StartCount: 0, EndCount: 3})
	evaluate(1, 0, 0)
	seed(hostRestartSample(3, 0), nil, hostRestartSample(3, 0))
	evaluate(1, 0, 0)
	seed(hostRestartSample(3, 0), hostRestartSample(0, 0), hostRestartSample(0, 0))
	evaluate(1, 0, 0)
	seed(hostRestartSample(0, -1), hostRestartSample(0, -1), hostRestartSample(0, -1))
	evaluate(1, 0, 0)
	seed(steady, steady, steady)
	send("PUT", rule, "admin", ruleBody(1, 4, true), 200, nil)
	if path := os.Getenv("CMP_TEST_PRE_SERVICE_RESTART_HOST_SQL"); path != "" {
		query, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		diagnosticExec(t, db, string(query), "tenant", "project")
		check(1, 0, 0)
	}
	evaluate(0, 1, 0)
	var closed alerts.Alert
	send("GET", project+"/alerts/"+first.ID, "viewer", "", 200, &closed)
	if closed.Status != "resolved" || !reflect.DeepEqual(first.ServiceRestartEvidence, closed.ServiceRestartEvidence) {
		t.Fatalf("rule edit or recovery rewrote the original trigger evidence: %+v", closed)
	}
	seed(hostRestartSample(0, 1), hostRestartSample(2, 3), hostRestartSample(4, 6))
	evaluate(1, 1, 0)
	openDetail(4, alerts.ServiceRestartCount{Name: "peer.service", StartCount: 1, EndCount: 6},
		alerts.ServiceRestartCount{Name: "worker.service", StartCount: 0, EndCount: 4})
	send("PUT", rule, "admin", ruleBody(2, 4, false), 200, nil)
	evaluate(0, 1, 1)

	var opened, resolved int
	err = db.QueryRowContext(t.Context(), `SELECT count(*) FILTER (WHERE event_type='project.alert.opened'),
		count(*) FILTER (WHERE event_type='project.alert.resolved') FROM cmp_operation_event_outbox WHERE sink_id='restart-test'`).Scan(&opened, &resolved)
	if err != nil || opened != 2 || resolved != 2 {
		t.Fatalf("unexpected restart notifications: opened=%d resolved=%d err=%v", opened, resolved, err)
	}
	var unrelated int
	err = db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_operation_event_outbox WHERE sink_id='restart-unrelated'`).Scan(&unrelated)
	if err != nil || unrelated != 0 {
		t.Fatalf("unrelated group received restart notifications: count=%d err=%v", unrelated, err)
	}
	const legacy = "07faa2a0-0641-46ad-87a1-f77337bab74f"
	diagnosticExec(t, db, `INSERT INTO cmp_project_alerts
		(alert_id,tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
		VALUES ($1,'tenant','project','linux_host_detail_threshold','site/linux/old/service_restart_increase',
			'linux-host','','','service_restart_increase')`, legacy)
	var historical alerts.Alert
	send("GET", project+"/alerts/"+legacy, "viewer", "", 200, &historical)
	if historical.ID != legacy || historical.ServiceRestartEvidence != nil {
		t.Fatalf("legacy detail invented trigger evidence: %+v", historical)
	}
}

func hostRestartSample(worker, peer int) json.RawMessage {
	counts := fmt.Sprintf(`"worker.service":%d`, worker)
	if peer >= 0 {
		counts += fmt.Sprintf(`,"peer.service":%d`, peer)
	}
	return json.RawMessage(`{"services":{"worker.service":"active","peer.service":"active"},"service_restarts":{` + counts + `}}`)
}
