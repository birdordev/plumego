package cloudtest

import (
	"bytes"
	"context"
	"net/http"
	"testing"
	"time"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceRedfishWorkerReadBudget(t *testing.T) {
	site := prepareRedfishChainSite(t)
	before := site.readHardware(t)
	remote := "redfish:" + powerBMC + ":lab"
	pitrExec(t, site.db, `INSERT INTO cmp_cloud_read_budgets (provider,remote_identity,api_class,min_interval_ms)
		VALUES ('redfish',$1,'identity',60000),('redfish',$1,'control-read',1)`, remote)
	pitrExec(t, site.db, `INSERT INTO cmp_operation_read_budgets (provider,tenant_id,account_id,region,api_class,min_interval_ms,next_at)
		VALUES ('redfish','tenant','bmc','lab','preflight',1,clock_timestamp()+interval '5 minutes'),
		       ('redfish','tenant','bmc','lab','observation',1,clock_timestamp()+interval '5 minutes')`)

	identityDue := consumeRedfishInventoryIdentity(t, site)
	reads := site.bmc.requests.Load()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	var report bytes.Buffer
	err := cloud.RunRedfishHardwareEvidence(ctx, inventory.NewStore(site.db), []string{"tenant", "project", "bmc", "lab", powerSystem},
		vSphereFixtureBearer, site.reader, &report)
	cancel()
	if err == nil || report.Len() != 0 || site.bmc.requests.Load() != reads {
		t.Fatalf("hardware evidence bypassed the identity budget consumed by inventory: %v", err)
	}
	op := site.submit(t, before, "metered-redfish-power", "/bare-metal/power", "power-on-bare-metal")
	site.approve(t, op.ID, "")
	reads = site.bmc.requests.Load()
	startRedfishBudgetWorker(t, site)
	waitRedfishReadDeferral(t, site, op.ID, "queued", 0, identityDue)
	if site.bmc.requests.Load() != reads {
		t.Fatal("operation reached the BMC despite the shared identity budget")
	}
	pitrExec(t, site.db, `UPDATE cmp_cloud_read_budgets SET min_interval_ms=1,next_at='-infinity' WHERE provider='redfish' AND api_class='identity'`)
	preflightDue := redfishReadRuleDue(t, site, "preflight")
	dueRedfishBudgetOperation(t, site, op.ID)
	waitRedfishReadDeferral(t, site, op.ID, "queued", 0, preflightDue)
	if site.bmc.requests.Load()-reads != 1 || site.bmc.writes.Load() != 0 {
		t.Fatal("resource preflight bypassed the local read budget")
	}

	site.bmc.changeDuringRead(site.db, op.ID, powerSystemPath, func(ctx context.Context) error {
		_, err := site.db.ExecContext(ctx, `UPDATE cmp_cloud_read_budgets SET next_at=clock_timestamp()+interval '5 minutes'
			WHERE (provider,remote_identity,api_class)=('redfish',$1,'control-read')`, remote)
		return err
	})
	pitrExec(t, site.db, `UPDATE cmp_operation_read_budgets SET next_at='-infinity' WHERE api_class='preflight'`)
	dueRedfishBudgetOperation(t, site, op.ID)
	assertRedfishFinalReadBlocked(t, site, op.ID)
	if site.bmc.readHook.Load() != nil {
		t.Fatal("the fault did not occur after the power dispatch was recorded")
	}

	assertRedfishPXEFinalReadBlocked(t, site, before)
	assertRedfishObservationBudget(t, site, before)
}

func consumeRedfishInventoryIdentity(t *testing.T, site *redfishChainSite) time.Time {
	t.Helper()
	plan := decodeSchedule(t, site.request(t, http.MethodPost, "/cloud-accounts/bmc/inventory-schedules", vSphereFixtureBearer, "", "",
		map[string]any{"region": "lab", "kind": "bare-metal", "interval_seconds": 300, "enabled": true}, http.StatusCreated))
	before := site.bmc.requests.Load()
	stop, wait := runManagedSchedule(t, site.db, cloud.InventoryScheduleExecutor(site.db, map[string]string{redfishChainProfileRef: site.reader}, nil))
	defer func() { stop(); wait() }()
	waitSiteScheduleOutcome(t, site.db, plan.ID, "success")
	var due time.Time
	if err := site.db.QueryRowContext(t.Context(), `SELECT next_at FROM cmp_cloud_read_budgets
		WHERE provider='redfish' AND api_class='identity' AND isfinite(next_at)`).Scan(&due); err != nil {
		t.Fatalf("inventory did not use the shared identity slot: %v", err)
	}
	if site.bmc.requests.Load()-before != 3 || !due.After(time.Now()) {
		t.Fatal("inventory did not complete with one metered request per resource")
	}
	return due
}

func startRedfishBudgetWorker(t *testing.T, site *redfishChainSite) {
	t.Helper()
	profiles := writeRedfishChainProfile(t, "worker.json", map[string]string{redfishChainProfileRef: site.writer})
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- cloud.RunWorker(ctx, site.db, cloud.WorkerConfig{Profiles: profiles}) }()
	t.Cleanup(func() {
		stop()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(8 * time.Second):
			t.Error("Redfish budget worker did not stop")
		}
	})
}

func redfishReadRuleDue(t *testing.T, site *redfishChainSite, class string) time.Time {
	t.Helper()
	var due time.Time
	if err := site.db.QueryRowContext(t.Context(), `SELECT next_at FROM cmp_operation_read_budgets
		WHERE (provider,tenant_id,account_id,region,api_class)=('redfish','tenant','bmc','lab',$1)`, class).Scan(&due); err != nil {
		t.Fatal(err)
	}
	return due
}

func dueRedfishBudgetOperation(t *testing.T, site *redfishChainSite, id string) {
	t.Helper()
	pitrExec(t, site.db, `UPDATE cmp_operation_tasks SET available_at=clock_timestamp() WHERE id=$1 AND status='queued'`, id)
}

func waitRedfishReadDeferral(t *testing.T, site *redfishChainSite, id, status string, attempts int, due time.Time) {
	t.Helper()
	pitrWait(t, "Redfish operation read deferral", func(ctx context.Context) (bool, error) {
		var deferred bool
		err := site.db.QueryRowContext(ctx, `SELECT o.status=$2 AND t.status='queued' AND t.lease_owner IS NULL AND t.attempts=$3
			AND t.available_at=$4 AND q.state='deferred'
			FROM cmp_instance_operations AS o JOIN cmp_operation_tasks AS t ON t.id=o.operation_id
			JOIN cmp_operation_queue_snapshot AS q USING (operation_id) WHERE o.operation_id=$1`, id, status, attempts, due).Scan(&deferred)
		return deferred, err
	})
}

func assertRedfishFinalReadBlocked(t *testing.T, site *redfishChainSite, id string) {
	t.Helper()
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	result := waitFixturePower(t, site.db, operations.NewStore(site.db), scope, vSphereFixtureBearer, id, "failed", false)
	if result.OutcomeReason != "dispatch_unavailable" || site.bmc.writes.Load() != 0 || site.bmc.pxeWrites.Load() != 0 {
		t.Fatalf("final read deferral was treated as an ambiguous or transmitted mutation: %+v", result)
	}
}

func assertRedfishPXEFinalReadBlocked(t *testing.T, site *redfishChainSite, before cloud.RedfishHardwareEvidence) {
	t.Helper()
	pitrExec(t, site.db, `UPDATE cmp_cloud_read_budgets SET next_at='-infinity';
		CREATE FUNCTION fixture_redfish_block_pxe_read() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
		    UPDATE cmp_cloud_read_budgets SET next_at=clock_timestamp()+interval '5 minutes'
		    WHERE provider='redfish' AND api_class='control-read';
		    RETURN NEW;
		END $$;
		CREATE TRIGGER fixture_redfish_block_pxe_read AFTER UPDATE OF status ON cmp_instance_operations
		FOR EACH ROW WHEN (NEW.status='applying' AND NEW.action='stage-bare-metal-pxe') EXECUTE FUNCTION fixture_redfish_block_pxe_read()`)
	op := site.submit(t, before, "metered-redfish-pxe", "/bare-metal/pxe", provider.StageBareMetalPXE)
	site.approve(t, op.ID, "")
	assertRedfishFinalReadBlocked(t, site, op.ID)
}

func assertRedfishObservationBudget(t *testing.T, site *redfishChainSite, before cloud.RedfishHardwareEvidence) {
	t.Helper()
	pitrExec(t, site.db, `UPDATE cmp_cloud_read_budgets SET next_at='-infinity'`)
	site.bmc.drop.Store(true)
	op := site.submit(t, before, "metered-redfish-observation", "/bare-metal/power", "power-on-bare-metal")
	site.approve(t, op.ID, "")
	pitrWait(t, "Redfish mutation with lost response", func(ctx context.Context) (bool, error) {
		var observed bool
		err := site.db.QueryRowContext(ctx, `SELECT o.status='observing' AND o.outcome_reason='submission_outcome_unknown' AND t.status='queued'
			FROM cmp_instance_operations AS o JOIN cmp_operation_tasks AS t ON t.id=o.operation_id WHERE o.operation_id=$1`, op.ID).Scan(&observed)
		return observed, err
	})
	reads := site.bmc.requests.Load()
	dueRedfishBudgetOperation(t, site, op.ID)
	waitRedfishReadDeferral(t, site, op.ID, "observing", 1, redfishReadRuleDue(t, site, "observation"))
	if site.bmc.requests.Load()-reads != 1 || site.bmc.writes.Load() != 1 {
		t.Fatal("readback bypassed the observation budget or replayed the action")
	}
	pitrExec(t, site.db, `UPDATE cmp_operation_read_budgets SET next_at='-infinity' WHERE api_class='observation'`)
	dueRedfishBudgetOperation(t, site, op.ID)
	site.wait(t, op.ID)
	if site.bmc.writes.Load() != 1 {
		t.Fatal("budget recovery replayed the already transmitted power action")
	}
}
