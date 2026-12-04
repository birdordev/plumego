package cloudtest

import (
	"os"
	"testing"

	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
)

func TestAcceptanceLiveKubernetesSiteNodeConditions(t *testing.T) {
	if os.Getenv("CLOUD_MANAGER_TEST_KUBERNETES_NODE_CONDITIONS") != "1" {
		t.Skip("no isolated live Kubernetes node condition fixture configured")
	}
	fixture := loadLiveKubernetesFixture(t)
	if fixture.NodeReader == "" || fixture.NodeReader == fixture.Reader.Token || fixture.NodeReader == fixture.WriterToken {
		t.Fatal("node condition acceptance requires a distinct node reader")
	}
	db, api, refresh := prepareLiveNodeAlertTest(t, fixture)
	page := refresh()
	readLiveNodeAlertTarget(t, page)
	expected := make(map[[2]string]bool)
	for _, node := range page.Nodes {
		for _, item := range [][2]string{
			{"memory_pressure", node.Conditions.MemoryPressure},
			{"disk_pressure", node.Conditions.DiskPressure},
			{"pid_pressure", node.Conditions.PIDPressure},
			{"network_unavailable", node.Conditions.NetworkUnavailable},
		} {
			if item[0] != "network_unavailable" && item[1] != "False" && item[1] != "True" {
				t.Fatalf("K3s node %s did not report %s", node.Name, item[0])
			}
			if item[1] == "True" {
				expected[[2]string{node.UID, item[0]}] = true
			}
		}
	}
	execBillingSummary(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+
		CASE WHEN (tenant_id,project_id)=('tenant','finance') THEN interval '-1 second' ELSE interval '1 hour' END`)
	store := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	if worked, err := store.EvaluateNext(t.Context()); !worked || err != nil {
		t.Fatalf("live node condition evaluation: worked=%t, error=%v", worked, err)
	}
	active := listNodeConditionAlerts(t, api, "finance", "active")
	for _, item := range active {
		key := [2]string{item.NodeUID, item.SourceStatus}
		if !expected[key] || item.AssetID != fixture.Reader.IdentityUID {
			t.Fatalf("live condition alarm mismatched the published snapshot: %+v", item)
		}
		delete(expected, key)
		t.Logf("verified live condition %s on node %s", item.SourceStatus, item.NodeUID)
	}
	if len(expected) != 0 {
		t.Fatalf("reported live conditions did not generate all alarms: %v", expected)
	}
	t.Logf("verified %d node snapshots and %d condition alarms on %s", len(page.Nodes), len(active), fixture.GitVersion)
}
