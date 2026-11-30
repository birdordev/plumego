package commands

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"with-cloud-manager/internal/operations"
)

func TestOperationReleaseChecksPredispatchFailure(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
	}{
		{"declared", ""},
		{"undeclared", "operation_dispatch_missing"},
		{"unexpected dispatch", "unexpected_operation_dispatch"},
		{"unexpected receipt", "unexpected_operation_dispatch"},
		{"unexpected replay", "unexpected_operation_dispatch"},
		{"postdispatch failure", ""},
		{"unknown outcome without dispatch", "operation_dispatch_missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			c := &f.policy.Cases[1]
			if tc.name == "undeclared" || tc.name == "postdispatch failure" || tc.name == "unknown outcome without dispatch" {
				c.ExpectNoDispatch = false
			}
			if tc.name == "unknown outcome without dispatch" {
				c.ExpectedStatus = "needs_review"
			}
			if tc.name == "unexpected receipt" {
				f.records[1].ProviderRequestID = "unexpected-remote-request"
			}
			server := serveReleaseFixture(t, f, func(r *http.Request, data any) (int, any) {
				if page, ok := data.(operations.EventPage); ok && page.HasMore && strings.HasSuffix(r.URL.Path, "/op-failed/events") {
					switch tc.name {
					case "undeclared", "unknown outcome without dispatch":
						page.Events[0].Status, page.Events[0].DispatchWorkerRevision = "queued", ""
					case "unexpected dispatch":
						page.Events[0].Status = "applying"
					}
					return http.StatusOK, page
				}
				if op, ok := data.(operations.Operation); ok && op.ID == "op-failed" && tc.name == "unexpected replay" {
					op.DispatchReplayed = true
					return http.StatusOK, op
				}
				return http.StatusOK, data
			})
			report, err := f.run(t, server, nil, nil)
			wantPass := tc.issue == ""
			if (err == nil) != wantPass || report.Passed != wantPass || len(report.Cases) != 2 || !report.Cases[0].Passed {
				t.Fatalf("unexpected predispatch verification: %+v, error = %v", report, err)
			}
			if !wantPass && !slices.Equal(report.Cases[1].Issues, []string{tc.issue}) {
				t.Fatalf("missing %q: %+v", tc.issue, report.Cases[1])
			}
		})
	}
}

func TestOperationReleaseChecksReplayWithoutWorkerRevision(t *testing.T) {
	for _, tc := range []struct {
		name, provider, action, revision string
		replayed, wantPass               bool
	}{
		{"idempotent AWS create", "aws-ec2", "create", "", true, true},
		{"invalid replay revision", "aws-ec2", "create", "invalid", true, false},
		{"AWS power replay", "aws-ec2", "start", "", true, false},
		{"Tencent create replay", "tencent-cvm", "create", "", true, false},
		{"revision without replay", "aws-ec2", "create", strings.Repeat("a", 40), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			for i := range f.policy.Cases {
				f.policy.Cases[i].Provider, f.policy.Cases[i].Action = tc.provider, tc.action
			}
			server := serveReleaseFixture(t, f, func(_ *http.Request, data any) (int, any) {
				if op, ok := data.(operations.Operation); ok && op.Status == "succeeded" {
					op.DispatchReplayed, op.ReplayWorkerRevision = tc.replayed, tc.revision
					return http.StatusOK, op
				}
				return http.StatusOK, data
			})
			report, err := f.run(t, server, nil, nil)
			if (err == nil) != tc.wantPass || report.Passed != tc.wantPass || len(report.Cases) != 2 || !report.Cases[1].Passed {
				t.Fatalf("unexpected replay verification: %+v, error = %v", report, err)
			}
			if !tc.wantPass && !slices.Equal(report.Cases[0].Issues, []string{"replay_worker_revision_unverified"}) {
				t.Fatalf("missing replay issue: %+v", report.Cases[0])
			}
		})
	}
}
