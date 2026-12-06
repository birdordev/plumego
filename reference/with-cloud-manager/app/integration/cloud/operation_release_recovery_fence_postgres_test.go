package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func TestAcceptanceReleaseRolloutAfterRecovery(t *testing.T) {
	db, ctx := dbtest.Open(t), t.Context()
	cloud := seedPITRPower(t, db)
	seedRolloutAuditReader(t, db)
	api := pitrAPI(t, db)
	releaseRolloutEditor(t, api, cloud.provider, cloud.region)(`"0"`, "start")
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cloud.serve(t, w, r)
	}))
	defer remote.Close()
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	stop := startPITRWorker(t, db, pitrWorkerProfile(t, cloud), "dispatch", cloudFixtureTransport{endpoint, remote.Client().Transport})
	defer stop()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(models.BuildRevisionHeader, strings.Repeat("a", 40))
		api.ServeHTTP(w, r)
	}))
	defer server.Close()
	store := operations.NewStore(db)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	readSnapshot := func(t *testing.T) operations.ProjectRolloutSnapshot {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/tenants/tenant/projects/project/operation-rollout", nil)
		r.Header.Set("Authorization", "Bearer "+pitrServiceToken)
		api.ServeHTTP(w, r)
		var payload struct {
			Data operations.ProjectRolloutSnapshot `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil || w.Code != http.StatusOK || payload.Data.Validate() != nil {
			t.Fatalf("无法读取有效的放量快照: HTTP %d %s (%v)", w.Code, w.Body.String(), err)
		}
		return payload.Data
	}
	now := func() time.Time {
		t.Helper()
		var timestamp time.Time
		if err := db.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&timestamp); err != nil {
			t.Fatal(err)
		}
		return timestamp
	}
	dispatch := func(key string) operations.Operation {
		t.Helper()
		accepted := submitPITRPower(t, api, cloud, "start", key)
		waitPITRDone(t, db, accepted.ID)
		op, err := store.Get(ctx, pitrServiceToken, scope, accepted.ID)
		if err != nil || op.Status != "succeeded" || op.RolloutBinding == nil {
			t.Fatalf("fixture operation has no successful dispatch: %q, %v", op.Status, err)
		}
		return op
	}
	from := now()
	old := dispatch("before-recovery")
	until := now()
	if snapshot := readSnapshot(t); !snapshot.RecoveryFrozenAt.IsZero() || !snapshot.RecoveryCutoffAt.IsZero() {
		t.Fatal("未创建恢复代次时，放量快照包含冻结证据")
	}
	check := func(t *testing.T, op operations.Operation, start, end time.Time, issue string) {
		t.Helper()
		args, evidence := operationReleaseFixture(t, server.URL, cloud.provider, op, start, end, operationReleaseFixtureOptions{RequireRollout: true})
		var output bytes.Buffer
		err := commands.RunOperationsClient(t.Context(), args, server.URL, pitrServiceToken, bytes.NewReader(evidence), &output, server.Client().Transport)
		var report struct {
			Passed bool `json:"passed"`
			Cases  []struct {
				Passed bool `json:"passed"`
			} `json:"cases"`
		}
		want := issue == ""
		if json.Unmarshal(output.Bytes(), &report) != nil || report.Passed != want || (err == nil) != want ||
			len(report.Cases) != 1 || !report.Cases[0].Passed || !strings.Contains(output.String(), issue) {
			t.Fatalf("release verification expected %q: %s, error = %v", issue, &output, err)
		}
	}
	check(t, old, from, until, "")
	frozen, err := store.FreezeRecoveryDispatch(ctx, "fixture/recovery-freeze")
	if err != nil || !frozen.Frozen || frozen.CutoffAt == nil {
		t.Fatalf("could not freeze recovery: %v", err)
	}
	var frozenAt time.Time
	if err := db.QueryRowContext(ctx, `SELECT recorded_at FROM cmp_operation_recovery_fence_events
		WHERE generation=$1 AND action='freeze'`, frozen.Generation).Scan(&frozenAt); err != nil {
		t.Fatal(err)
	}
	t.Run("frozen", func(t *testing.T) {
		check(t, old, from, until, "rollout_recovery_frozen")
		snapshot := readSnapshot(t)
		if !snapshot.Recovery.Frozen || snapshot.Recovery.Generation != frozen.Generation ||
			!snapshot.RecoveryFrozenAt.Equal(frozenAt) || !snapshot.RecoveryCutoffAt.Equal(*frozen.CutoffAt) || snapshot.ThawProofSHA256 != "" {
			t.Fatalf("放量快照未返回已提交的冻结记录: %+v", snapshot)
		}
	})
	proof := operations.RecoveryProof{Version: 1, Generation: frozen.Generation, FreezeEvidence: frozen.FreezeEvidence,
		Evidence: "fixture/recovery-thaw", CutoffAt: *frozen.CutoffAt, CoverageFrom: from,
		ExpectedOperations: []operations.RecoveryAdmission{proofAdmission(old, old.Status)}}
	thawed, err := store.ThawRecoveryDispatch(ctx, proof, sha256.Sum256([]byte("fixture/thaw-proof")))
	if err != nil || thawed.Frozen {
		t.Fatalf("could not thaw recovery: %v", err)
	}
	snapshot := readSnapshot(t)
	if snapshot.Recovery.Frozen || snapshot.Recovery.Generation != frozen.Generation || snapshot.Recovery.ThawedAt.IsZero() ||
		!snapshot.RecoveryFrozenAt.Equal(frozenAt) || !snapshot.RecoveryCutoffAt.Equal(proof.CutoffAt) ||
		snapshot.ThawProofSHA256 == "" || snapshot.ThawProofSHA256 != thawed.ThawProofSHA256 {
		t.Fatalf("放量快照未关联同一代次的冻结和解冻记录: %+v", snapshot)
	}
	t.Run("old dispatch", func(t *testing.T) {
		check(t, old, from, until, "rollout_scope_unverified")
	})
	// 模拟厂商侧独立关机，为同一实例的新派发保留相同的版本绑定。
	cloud.running.Store(false)
	fresh := dispatch("after-recovery")
	if fresh.ID == old.ID || *fresh.RolloutBinding != *old.RolloutBinding || cloud.writes.Load() != 2 {
		t.Fatal("fixture did not produce two distinct dispatches with the same version binding")
	}
	check(t, fresh, from, now(), "")
}
