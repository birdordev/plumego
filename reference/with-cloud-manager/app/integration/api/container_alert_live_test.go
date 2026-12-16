package apitest

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
)

func assertLiveContainerAlert(t *testing.T, ctx context.Context, db *sql.DB,
	send func(string, string, string, string, int, any) string, runtime, engine string, containers localruntime.ContainerPage) {
	t.Helper()
	uid := ""
	for _, item := range containers.Items {
		if item.Health == "unhealthy" {
			uid = item.ID
		}
	}
	if uid == "" || containers.Unhealthy != 1 {
		t.Fatalf("expected exactly one genuinely unhealthy container: %+v", containers)
	}
	controller := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	wait := func(check func(alerts.Alert) bool) alerts.Alert {
		t.Helper()
		for {
			_, err := db.ExecContext(ctx, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+
				CASE WHEN (tenant_id,project_id)=('tenant','project') THEN interval '-1 second' ELSE interval '1 hour' END`)
			if err != nil {
				t.Fatal(err)
			}
			if worked, err := controller.EvaluateNext(ctx); !worked || err != nil {
				t.Fatalf("evaluate project alerts worked=%v: %v", worked, err)
			}
			var page alerts.Page
			send("GET", "/v1/tenants/tenant/projects/project/alerts?rule="+runtime+"_container_unhealthy&status=all", "viewer", "", 200, &page)
			if len(page.Items) > 1 {
				t.Fatalf("deduplication failed: %+v", page)
			}
			if len(page.Items) == 1 && check(page.Items[0]) {
				return page.Items[0]
			}
			select {
			case <-ctx.Done():
				t.Fatal("live " + runtime + " alert condition did not complete")
			case <-time.After(2 * time.Second):
			}
		}
	}
	open := wait(func(item alerts.Alert) bool {
		return item.Status == "open" && item.SubjectID == "mac/"+engine+"/"+uid && item.ResourceKind == runtime+"-container"
	})
	t.Log("live " + runtime + " alert opened; restore the test container's health now")
	wait(func(item alerts.Alert) bool { return item.ID == open.ID && item.ResolutionReason == "aligned" })
	t.Log("live " + runtime + " alert resolved from the recovered runtime observation")
}
