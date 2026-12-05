package cloudtest

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
)

func TestAcceptanceKubernetesNodeDrainSettlesUnsentEvictions(t *testing.T) {
	for _, tc := range []struct {
		name, path, token string
		ordinal           int
		respond           func(*testing.T, http.ResponseWriter, *siteNodeSchedulingFixture)
	}{
		{"node-uncordoned", "/api/v1/nodes/server-z", drainReaderToken, 1,
			func(t *testing.T, w http.ResponseWriter, node *siteNodeSchedulingFixture) {
				node.mu.Lock()
				doc := node.node()
				node.mu.Unlock()
				doc["spec"] = map[string]bool{"unschedulable": false}
				writeWorkloadFixture(t, w, doc)
			}},
		{"version-changed", "/version", drainReaderToken, 1,
			func(t *testing.T, w http.ResponseWriter, _ *siteNodeSchedulingFixture) {
				writeWorkloadFixture(t, w, map[string]string{"gitVersion": "v1.32.0+k3s1"})
			}},
		{"writer-denied-on-second-pod", "/api/v1/namespaces/anchor", drainWriterToken, 2,
			func(_ *testing.T, w http.ResponseWriter, _ *siteNodeSchedulingFixture) {
				w.WriteHeader(http.StatusForbidden)
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := &nodeDrainOperationFixture{inventory: siteNodeSchedulingFixture{unschedulable: true}}
			site, _ := prepareNodeDrainOperation(t, fixture)
			scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"0"`,
				`{"rules":[{"region":"dev-local","action":"drain-node"}]}`, http.StatusOK)
			input := nodeDrainSubmitInput(t, site, fixture)
			op := submitSiteWorkloadOperation(t, site.api, siteDrainPath, "drain-predispatch-read", site.version, input, http.StatusAccepted)
			var injected atomic.Bool
			fixture.mu.Lock()
			fixture.interceptRead = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != tc.path || r.Header.Get("Authorization") != "Bearer "+tc.token || injected.Load() {
					return false
				}
				var armed bool
				err := site.db.QueryRowContext(r.Context(), `SELECT phase='armed' AND sends=1 FROM cmp_node_drain_steps
					WHERE (operation_id,ordinal)=($1,$2)`, op.ID, tc.ordinal).Scan(&armed)
				if err != nil {
					t.Error(err)
					return false
				}
				if !armed {
					return false
				}
				tc.respond(t, w, &fixture.inventory)
				injected.Store(true)
				return true
			}
			fixture.mu.Unlock()
			approveSiteWorkload(t, site.api, op.ID, siteReviewerToken, http.StatusOK)
			stop := startWorkloadScaleWorker(t, site.db, site.manifest)
			defer stop()
			if tc.ordinal == 2 {
				waitWorkloadScale(t, site.db, op.ID, "observing")
				fixture.mu.Lock()
				fixture.goneA = true
				fixture.mu.Unlock()
				expediteWorkloadScale(t, site.db, op.ID)
				waitNodeDrainStep(t, site.db, op.ID, 1, "absent", 1)
			}
			var status, reason, phase, queue string
			var sends int
			var armedAt bool
			pitrWait(t, "post-registration eviction failure settlement", func(ctx context.Context) (bool, error) {
				if !injected.Load() {
					return false, nil
				}
				err := site.db.QueryRowContext(ctx, `SELECT o.status,o.outcome_reason,s.phase,s.sends,s.last_armed_at IS NOT NULL,q.status
					FROM cmp_node_drain_steps s JOIN cmp_instance_operations o USING (operation_id)
					JOIN cmp_operation_tasks q ON q.id=s.operation_id WHERE (s.operation_id,s.ordinal)=($1,$2)`, op.ID, tc.ordinal).
					Scan(&status, &reason, &phase, &sends, &armedAt, &queue)
				return queue != "leased", err
			})
			if status != "needs_review" || reason != "node_drain_dispatch_blocked" || phase != "pending" || sends != 0 || armedAt || queue != "done" {
				t.Fatalf("未发送的驱逐被登记为 %s/%s，步骤 %s，派发次数 %d，派发时间 %t，队列 %s", status, reason, phase, sends, armedAt, queue)
			}
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			if fixture.attemptA != tc.ordinal-1 || fixture.attemptB != 0 {
				t.Fatalf("驱逐写请求计数异常，首个 Pod %d，后续 Pod %d", fixture.attemptA, fixture.attemptB)
			}
		})
	}
}
