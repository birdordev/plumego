package cloudtest

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/operations"
)

func TestAcceptancePriorityCloudPowerReceiptLoss(t *testing.T) {
	for _, target := range priorityRolloutTargets() {
		t.Run(target.provider, func(t *testing.T) {
			t.Parallel()
			db := dbtest.Open(t)
			if err := cloudmanager.MigrateCloudManager(t.Context(), db); err != nil {
				t.Fatal(err)
			}
			fixture := target.fixture()
			fixture.dropStartReceipt = true
			seedPowerDrillData(t, db, fixture, target.parked)
			sink, err := delivery.NewDestination(delivery.Config{ID: "power-receipt-loss", Tenant: "tenant", Project: "project",
				Endpoint: "https://receiver.invalid/events", Secret: "fixture-power-receipt-evidence-event-key"})
			if err != nil {
				t.Fatal(err)
			}
			if err := delivery.NewStore(db).Register(t.Context(), sink); err != nil {
				t.Fatal(err)
			}
			api := pitrAPI(t, db)
			remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fixture.serve(t, w, r)
			}))
			defer remote.Close()
			endpoint, err := url.Parse(remote.URL)
			if err != nil {
				t.Fatal(err)
			}
			stop := startPITRWorker(t, db, pitrWorkerProfile(t, fixture), "dispatch", cloudFixtureTransport{endpoint, remote.Client().Transport})
			defer stop()
			for i, action := range []string{"start", "stop"} {
				op := submitPITRPower(t, api, fixture, action, "receipt-loss-"+action)
				waitPITRDone(t, db, op.ID)
				assertPITREvidence(t, db, op.ID, "succeeded", "done", true)
				wantState := "running"
				if action == "stop" {
					wantState = "stopped"
				}
				assertPITRProjection(t, db, fixture, wantState)
				if fixture.writes.Load() != int32(i+1) {
					t.Fatalf("%s was sent more than once: writes=%d", action, fixture.writes.Load())
				}
				verifyReceiptLossEventPages(t, api, op.ID)
			}
		})
	}
}

func verifyReceiptLossEventPages(t *testing.T, api http.Handler, id string) {
	t.Helper()
	path := "/v1/tenants/tenant/projects/project/operations/" + url.PathEscape(id) + "/events"
	var first, next operations.EventPage
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, path+"?limit=2", pitrServiceToken, "", "", http.StatusOK), &first)
	if !first.HasMore || len(first.Events) != 2 || first.Events[0].Status != "queued" || first.Events[0].PowerEvidence != nil {
		t.Fatalf("invalid admission and dispatch page: %+v", first)
	}
	dispatch := first.Events[1]
	legacy := dispatch
	legacy.PowerEvidence = nil
	fingerprint := legacy.CursorFingerprintFor(id)
	if dispatch.CursorFingerprint != fingerprint {
		t.Fatal("adding power evidence changed the existing cursor")
	}
	query := url.Values{"after": {strconv.FormatInt(dispatch.Sequence, 10)}, "after_fingerprint": {fingerprint}}
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, path+"?"+query.Encode(), pitrServiceToken, "", "", http.StatusOK), &next)
	if next.HasMore || next.VerifiedAfterFingerprint != fingerprint || len(next.Events) != 2 {
		t.Fatalf("legacy cursor did not recover both later phases: %+v", next)
	}
	for _, phase := range []struct {
		event          operations.OperationEvent
		status, reason string
	}{
		{dispatch, "applying", "dispatch_recorded"},
		{next.Events[0], "observing", "submission_outcome_unknown"},
		{next.Events[1], "succeeded", "desired_state_observed"},
	} {
		ev := phase.event.PowerEvidence
		if phase.event.Status != phase.status || ev == nil || ev.OutcomeReason != phase.reason ||
			ev.ProviderReceiptPresent == nil || *ev.ProviderReceiptPresent {
			t.Fatalf("missing evidence for %s: %+v", phase.status, phase.event)
		}
	}
}
