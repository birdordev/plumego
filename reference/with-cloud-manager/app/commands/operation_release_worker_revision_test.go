package commands

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

func TestOperationReleaseRequiresWorkerDispatchEvidence(t *testing.T) {
	for _, scenario := range []struct {
		name, dispatch, replay, issue string
		legacyReplay                  bool
		unsafeFailure                 bool
	}{
		{name: "approved-dispatch-and-predispatch-failure"},
		{name: "unknown-dispatch", dispatch: "missing", issue: "dispatch_worker_revision_unverified"},
		{name: "stale-dispatch", dispatch: "stale", issue: "dispatch_worker_revision_unverified"},
		{name: "multiple-dispatches", dispatch: "multiple", issue: "dispatch_worker_revision_unverified"},
		{name: "approved-replay", replay: "approved"},
		{name: "stale-aws-replay", replay: "stale", issue: "replay_worker_revision_unverified"},
		{name: "old-worker-replay", legacyReplay: true, issue: "replay_worker_revision_unverified"},
		{name: "unexpected-dispatch-for-negative-case", unsafeFailure: true, issue: "unexpected_operation_dispatch"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			f.customDispatch = true
			f.policy.RequireAPIRevision = true
			f.policy.RequireWorkerRevision = true
			f.policy.Cases[1].ExpectNoDispatch = true
			f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
			if scenario.replay != "" || scenario.legacyReplay {
				for i := range f.policy.Cases {
					f.policy.Cases[i].Provider, f.policy.Cases[i].Action = "aws-ec2", "create"
				}
			}
			server := serveReleaseFixture(t, f, func(r *http.Request, data any) (int, any) {
				if op, ok := data.(operations.Operation); ok && op.Status == "succeeded" &&
					(scenario.replay != "" || scenario.legacyReplay) {
					op.DispatchReplayed = true
					switch scenario.replay {
					case "approved":
						op.ReplayWorkerRevision = f.policy.Revision
					case "stale":
						op.ReplayWorkerRevision = strings.Repeat("b", 40)
					}
					return http.StatusOK, op
				}
				page, ok := data.(operations.EventPage)
				if !ok || page.HasMore || (page.Events[0].Status != "succeeded" && !scenario.unsafeFailure) {
					return http.StatusOK, data
				}
				dispatch := operations.OperationEvent{Sequence: 8, Status: "applying", RecordedAt: f.policy.From.Add(time.Minute),
					DispatchWorkerRevision: f.policy.Revision}
				switch scenario.dispatch {
				case "missing":
					dispatch.DispatchWorkerRevision = ""
				case "stale":
					dispatch.DispatchWorkerRevision = strings.Repeat("b", 40)
				case "multiple":
					duplicate := dispatch
					duplicate.Sequence = 9
					page.Events[0].Sequence = 10
					page.NextAfter = 10
					page.Events = append([]operations.OperationEvent{duplicate}, page.Events...)
				}
				page.Events = append([]operations.OperationEvent{dispatch}, page.Events...)
				return http.StatusOK, page
			})
			report, err := f.run(t, server, nil, nil)
			passed := scenario.issue == ""
			if (err == nil) != passed || report.Passed != passed || !report.WorkerRevisionRequired ||
				report.APIRevisionVerified == nil || !*report.APIRevisionVerified {
				t.Fatalf("worker revision gate: %+v %v", report, err)
			}
			index := 0
			if scenario.unsafeFailure {
				index = 1
			}
			if !passed && !slices.Equal(report.Cases[index].Issues, []string{scenario.issue}) {
				t.Fatalf("expected %s: %+v", scenario.issue, report.Cases[index])
			}
		})
	}
}
