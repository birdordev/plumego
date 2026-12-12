package cloudtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/fleet"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/app/services/events"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceKubernetesNodeAlertReceiptCommand(t *testing.T) {
	db, api, fixture, scheduleID := prepareKubernetesSiteNodeAlertFixture(t)
	execBillingSummary(t, db, `UPDATE cmp_operation_event_sinks SET enabled=false WHERE sink_id IN ('kube-owner','kube-shared')`)
	config, received := startLiveNodeAlertReceiver(t, db)
	path := filepath.Join(t.TempDir(), "webhooks.json")
	saveWorkloadProfile(t, path, []delivery.Config{config})
	evaluate := func() {
		t.Helper()
		execBillingSummary(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+
			CASE WHEN (tenant_id,project_id)=('tenant','finance') THEN interval '-1 second' ELSE interval '1 hour' END`)
		evaluator := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
		if worked, err := evaluator.EvaluateNext(t.Context()); !worked || err != nil {
			t.Fatalf("node alert evaluation: worked=%t, error=%v", worked, err)
		}
	}
	observe := func(ready string) {
		t.Helper()
		fixture.secondNode.Store(&provider.ClusterNode{UID: "uid-agent", Name: "agent-a", Ready: ready})
		execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, scheduleID)
		waitSiteScheduleOutcome(t, db, scheduleID, "success")
	}
	now := func() time.Time {
		t.Helper()
		var at time.Time
		if err := db.QueryRowContext(t.Context(), "SELECT clock_timestamp()").Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at.UTC()
	}
	observe("True")
	baseline := now()
	evaluate()
	if active := listLiveNodeAlerts(t, api, "finance", "active"); len(active) != 0 {
		t.Fatal("baseline already has an active node alert")
	}
	observe("Unknown")
	fault := now()
	evaluate()
	active := listLiveNodeAlerts(t, api, "finance", "active")
	if len(active) != 1 {
		t.Fatalf("expected one active node alert, got %d", len(active))
	}
	first := waitLiveNodeAlertDelivery(t, received, active[0], "project.alert.opened", "")
	opened := waitLiveNodeAlertDelivery(t, received, active[0], "project.alert.opened", "")
	if first.ID != opened.ID || first.PayloadSHA256 != opened.PayloadSHA256 {
		t.Fatal("retry changed the signed receipt identity")
	}
	observe("True")
	recovery := now()
	evaluate()
	closed := listLiveNodeAlerts(t, api, "finance", "resolved")
	if len(closed) != 1 || closed[0].ID != active[0].ID {
		t.Fatal("recovery did not close the same node alert")
	}
	resolved := waitLiveNodeAlertDelivery(t, received, closed[0], "project.alert.resolved", "aligned")
	verifyLiveNodeAlertSettled(t, db, active[0].ID)

	plan := receiptTestFleetPlan()
	planJSON, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(planJSON)
	planSHA := hex.EncodeToString(digest[:])
	sample := func(at time.Time, condition, uid string) fleet.DrillSample {
		return receiptTestSample(plan, planSHA, at, condition, uid)
	}
	manifest := delivery.NodeAlertManifest{Sink: config.ID, Tenant: plan.Tenant, Project: plan.Project,
		Site: plan.Site, Account: localKubeAccount, ClusterID: "anchor-uid", AlertID: active[0].ID,
		Deadline: now(), MaximumDelayMS: 30000, Opened: nodeAlertReceipt(opened), Resolved: nodeAlertReceipt(resolved)}
	run := func(ctx context.Context, m delivery.NodeAlertManifest, uid, digest, wantIssue string, wantErr bool) {
		t.Helper()
		input, err := json.Marshal(map[string]any{
			"plan": plan, "plan_sha256": digest, "scenario": "agent-loss", "node": "agent-a",
			"require_20": true, "maximum_recovery_ms": 60000, "maximum_api_read_ms": 3000,
			"baseline": sample(baseline, "ready", uid), "failure": sample(fault, "unknown", uid),
			"recovered": sample(recovery, "ready", uid), "delivery": m,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err = events.RunEventCommand(ctx, db, []string{"event-verify-node-alert", config.ID}, path, bytes.NewReader(input), &out)
		if (err != nil) != wantErr {
			t.Fatalf("unexpected command error %v: %s", err, &out)
		}
		if wantErr && wantIssue == "" {
			if out.Len() != 0 {
				t.Fatal("invalid input produced a verification report")
			}
			return
		}
		var report struct {
			Drill    fleet.DrillReport        `json:"drill"`
			Delivery delivery.NodeAlertReport `json:"delivery"`
		}
		if err := json.Unmarshal(out.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		if !report.Drill.Passed || report.Drill.Nodes != 20 ||
			report.Delivery.Passed != (wantIssue == "") || report.Delivery.Issue != wantIssue {
			t.Fatalf("unexpected drill and delivery report: %s", &out)
		}
		if report.Delivery.Passed && (report.Delivery.NodeUID != uid || report.Delivery.AlertID != m.AlertID ||
			report.Delivery.Opened == nil || report.Delivery.Opened.Attempts != 2 ||
			report.Delivery.Resolved == nil || report.Delivery.Resolved.HTTPStatus != 204) {
			t.Fatalf("success missed receipt details: %s", &out)
		}
	}
	run(t.Context(), manifest, "uid-agent", planSHA, "", false)
	run(t.Context(), manifest, "replacement-uid", planSHA, "alert_target_mismatch", true)
	run(t.Context(), manifest, "uid-agent", strings.Repeat("f", 64), "", true)
	modified := manifest
	modified.Opened.BodySHA256 = strings.Repeat("f", 64)
	run(t.Context(), modified, "uid-agent", planSHA, "opened_body_digest_mismatch", true)
	modified = manifest
	modified.Resolved.DeliveryID = "00000000-0000-4000-8000-000000000005"
	run(t.Context(), modified, "uid-agent", planSHA, "resolved_delivery_missing", true)
	modified = manifest
	modified.MaximumDelayMS = 1
	run(t.Context(), modified, "uid-agent", planSHA, "opened_delivery_outside_window", true)
	execBillingSummary(t, db, `UPDATE cmp_project_alerts SET resolution_reason='monitoring_ended' WHERE alert_id=$1::uuid`, manifest.AlertID)
	run(t.Context(), manifest, "uid-agent", planSHA, "node_recovery_unconfirmed", true)
}

func nodeAlertReceipt(event liveNodeAlertDelivery) delivery.NodeAlertReceipt {
	return delivery.NodeAlertReceipt{DeliveryID: event.ID, BodySHA256: hex.EncodeToString(event.PayloadSHA256[:]), ReceivedAt: event.ReceivedAt}
}

func receiptTestFleetPlan() fleet.Plan {
	plan := fleet.Plan{ID: "site-fleet", Tenant: "tenant", Project: "finance", Site: localKubeSite,
		Endpoint: "https://k3s.example.test:6443", PodCIDR: "10.42.0.0/16", ServiceCIDR: "10.43.0.0/16",
		Version: "v1.34.11+k3s1", OSID: "ubuntu", OSVersion: "24.04", SSHUser: "root", BinarySHA256: strings.Repeat("a", 64)}
	for i := 1; i <= 20; i++ {
		name, role := fmt.Sprintf("agent-%02d", i-3), "agent"
		if i <= 3 {
			name, role = fmt.Sprintf("server-%02d", i), "server"
		} else if i == 4 {
			name = "agent-a"
		}
		plan.Nodes = append(plan.Nodes, fleet.Node{Name: name, Role: role, Address: fmt.Sprintf("192.168.32.%d", i),
			SystemID: fmt.Sprintf("10000000-0000-4000-8000-%012d", i), Account: "bmc-site", OwnershipRevision: 1})
	}
	return plan
}

func receiptTestSample(plan fleet.Plan, digest string, at time.Time, condition, uid string) fleet.DrillSample {
	observation := fleet.FleetObservation{Site: plan.Site, At: at, APIReady: true, APILatencyMS: 8}
	for _, node := range plan.Nodes {
		n := fleet.NodeObservation{Name: node.Name, Role: node.Role, UID: "uid-" + node.Name, Condition: "ready"}
		if node.Role == "server" {
			ready := true
			n.EtcdReady = &ready
		}
		if node.Name == "agent-a" {
			n.UID, n.Condition = uid, condition
		}
		observation.Nodes = append(observation.Nodes, n)
	}
	return fleet.DrillSample{PlanSHA: digest, ClusterUID: "kube-system-uid", Observation: observation}
}
