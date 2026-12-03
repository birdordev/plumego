package cloudtest

import (
	"context"
	"net/http"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
)

func TestAcceptanceKubernetesNodeDrainRechecksAuthorizationBeforeEachWrite(t *testing.T) {
	for _, tc := range []struct {
		name    string
		ordinal int
		block   func(*testing.T, siteWriteFixture)
	}{
		{name: "rollout revoked before first eviction", ordinal: 1, block: revokeNodeDrainRollout},
		{name: "recovery frozen before second eviction", ordinal: 2, block: freezeNodeDrainRecovery},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reached, proceed := make(chan struct{}), make(chan struct{})
			fixture := &nodeDrainOperationFixture{
				inventory: siteNodeSchedulingFixture{unschedulable: true},
				onWriterAnchor: func(ctx context.Context, ordinal int) {
					if ordinal == tc.ordinal {
						close(reached)
						select {
						case <-proceed:
						case <-ctx.Done():
						}
					}
				},
			}
			site, _ := prepareNodeDrainOperation(t, fixture)
			scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"0"`,
				`{"rules":[{"region":"dev-local","action":"drain-node"}]}`, http.StatusOK)
			input := nodeDrainSubmitInput(t, site, fixture)
			op := submitSiteWorkloadOperation(t, site.api, siteDrainPath, "drain-write-guard", site.version, input, http.StatusAccepted)
			approveSiteWorkload(t, site.api, op.ID, siteReviewerToken, http.StatusOK)
			stop := startWorkloadScaleWorker(t, site.db, site.manifest)
			defer stop()
			func() {
				defer close(proceed)
				if tc.ordinal == 2 {
					waitWorkloadScale(t, site.db, op.ID, "observing")
					fixture.mu.Lock()
					fixture.goneA = true
					fixture.mu.Unlock()
					expediteWorkloadScale(t, site.db, op.ID)
					waitNodeDrainStep(t, site.db, op.ID, 1, "absent", 1)
				}
				select {
				case <-reached:
				case <-time.After(10 * time.Second):
					t.Fatal("worker did not reach the final remote identity check")
				}
				waitNodeDrainStep(t, site.db, op.ID, tc.ordinal, "armed", 1)
				tc.block(t, site)
			}()
			if reason := waitWorkloadScale(t, site.db, op.ID, "needs_review"); reason != "node_drain_dispatch_blocked" {
				t.Fatalf("blocked write was not recorded: %s", reason)
			}
			waitNodeDrainStep(t, site.db, op.ID, tc.ordinal, "pending", 0)
			if tc.ordinal == 2 {
				waitNodeDrainStep(t, site.db, op.ID, 1, "absent", 1)
			}
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			if fixture.attemptA != tc.ordinal-1 || fixture.attemptB != 0 {
				t.Fatalf("blocked operation reached Kubernetes: %d/%d eviction calls", fixture.attemptA, fixture.attemptB)
			}
		})
	}
}

func revokeNodeDrainRollout(t *testing.T, site siteWriteFixture) {
	t.Helper()
	scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"1"`, `{"rules":[]}`, http.StatusOK)
}

func freezeNodeDrainRecovery(t *testing.T, site siteWriteFixture) {
	t.Helper()
	if fence, err := operations.NewStore(site.db).FreezeRecoveryDispatch(t.Context(), "drain-write-guard"); err != nil || !fence.Frozen {
		t.Fatalf("freeze operation dispatch: %+v %v", fence, err)
	}
}
