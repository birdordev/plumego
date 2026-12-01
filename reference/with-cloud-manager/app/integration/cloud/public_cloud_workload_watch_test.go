package cloudtest

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptancePublicCloudWorkloadWatch(t *testing.T) {
	for _, cluster := range publicCloudClusterFixtures() {
		t.Run(cluster.command, func(t *testing.T) {
			t.Parallel()
			testPublicCloudWorkloadWatch(t, cluster)
		})
	}
}

type watchRound struct {
	expected, next string
	change         bool
	throttle       bool
	reset          bool
	brokenGzip     bool
	relistFrom     string
	relistInternal bool
}

func testPublicCloudWorkloadWatch(t *testing.T, cluster *clusterFixture) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	const actor, reviewer = "fixture-watch-inventory-operator", "fixture-watch-inventory-reviewer"
	const rotated = "fixture-rotated-observation-bearer"
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: cluster.vendor, region: cluster.region,
		volume: "fixture-volume", id: "fixture-snapshot", class: "standard"}, cluster.remoteIdentity(), actor, reviewer)
	var phase atomic.Pointer[watchRound]
	var denyRotatedLists atomic.Bool
	var rotatedWatches, rejectedLists atomic.Int32
	f := &workloadFixture{http2: true, alternateBearer: rotated, watch: func(w http.ResponseWriter, r *http.Request, kind string) {
		round := phase.Load()
		version := r.URL.Query().Get("resourceVersion")
		if kind != "Deployment" {
			if version != "3" {
				t.Error("unaffected resource cursor advanced")
			}
			return
		}
		if round.relistFrom != "" && version == round.expected {
			code, reason := http.StatusGone, "Expired"
			if round.relistInternal {
				code, reason = http.StatusInternalServerError, "InternalError"
			}
			writeWorkloadFixture(t, w, map[string]any{"type": "ERROR",
				"object": map[string]any{"kind": "Status", "code": code, "reason": reason}})
			return
		}
		expected := round.expected
		if round.relistFrom != "" {
			expected = round.relistFrom
		}
		if version != expected {
			t.Errorf("watch resumed from %q, expected %q", version, expected)
		}
		if round.throttle {
			w.Header().Set("Retry-After", "37")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if round.brokenGzip {
			writeTruncatedWatch(t, w, round.next)
			return
		}
		if round.change {
			writeWorkloadFixture(t, w, map[string]any{"type": "MODIFIED", "object": map[string]any{
				"kind": "Deployment", "apiVersion": "apps/v1",
				"metadata": map[string]string{"uid": "uid-billing", "name": "billing", "namespace": "allowed", "resourceVersion": "4"},
				"status":   map[string]int{"readyReplicas": 2}}})
		}
		writeWorkloadFixture(t, w, map[string]any{"type": "BOOKMARK",
			"object": map[string]any{"metadata": map[string]string{"resourceVersion": round.next}}})
		if round.reset {
			if r.ProtoMajor != 2 {
				t.Error("watch fixture did not negotiate HTTP/2")
			}
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Error(err)
			}
			panic(http.ErrAbortHandler)
		}
	}, mutation: func(w http.ResponseWriter, r *http.Request) bool {
		if _, _, found := workloadListType(r.URL.Path); !found || r.Header.Get("Authorization") != "Bearer "+rotated {
			return false
		}
		if r.URL.Query().Get("watch") == "true" {
			rotatedWatches.Add(1)
		} else if denyRotatedLists.Load() {
			rejectedLists.Add(1)
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		return false
	}, listVersion: func(kind string) string {
		if round := phase.Load(); kind == "Deployment" && round != nil && round.relistFrom != "" {
			return round.relistFrom
		}
		return "3"
	}}
	scan, refresh, profile, kubePath, credentials := prepareWorkloadFixture(t, db, cluster, f)
	if err := scan(); err != nil {
		t.Fatal(err)
	}
	probe := newWorkloadStatusProbe(t, db, cluster, actor)
	initialStatus := probe.read(t, "project", "", http.StatusOK)
	if initialStatus.State != "not_configured" || initialStatus.Snapshot != nil || initialStatus.Watch != nil {
		t.Fatalf("unexpected status before the first snapshot: %+v", initialStatus)
	}
	probe.read(t, "project", "&offset=1", http.StatusBadRequest)
	probe.read(t, "other", "", http.StatusNotFound)
	f.mode.Store(workloadEmpty)
	if err := refresh(); err != nil {
		t.Fatal(err)
	}
	f.mode.Store(workloadHealthy)

	var plan int64
	if err := db.QueryRowContext(ctx, `INSERT INTO cmp_inventory_schedules
		(tenant_id,account_id,region,kind,target_id,interval_seconds)
		VALUES ('tenant',$1,$2,$3,$4,60) RETURNING schedule_id`,
		cluster.vendor, cluster.region, controller.WorkloadWatchScheduleKind, cluster.id).Scan(&plan); err != nil {
		t.Fatal(err)
	}
	if !cloudmanager.ValidCommand([]string{"workload-controller"}) {
		t.Fatal("workload controller command is unavailable")
	}
	pending := probe.read(t, "project", "", http.StatusOK)
	if pending.State != "pending" || pending.Snapshot == nil || pending.Snapshot.Total != 0 ||
		pending.Snapshot.WatchRoundStartedAt != nil || pending.Watch == nil || !pending.Watch.Enabled {
		t.Fatalf("full list was reported as a verified watch: %+v", pending)
	}
	profiles := map[string]string{workloadRef: profile}
	manifest := filepath.Join(t.TempDir(), "controller.json")
	saveWorkloadProfile(t, manifest, profiles)
	execute := cloud.InventoryScheduleExecutor(db, profiles, nil)
	controllerDB, fault := workerDBWithLostCommitReply(t, db)
	var loseNextWatchCommit atomic.Bool
	loseNextWatchCommit.Store(true)
	fault.afterQuery = func(query string) {
		if strings.Contains(query, "RETURNING stamp.lease_until,stamp.at_time") && loseNextWatchCommit.Swap(false) {
			fault.armed.Store(true)
		}
	}
	var dispatchLog bytes.Buffer
	runRole := func(ctx context.Context, _ controller.Execute) error {
		return cloud.RunController(ctx, controllerDB, manifest, true, &dispatchLog)
	}
	run := func(round watchRound) {
		t.Helper()
		phase.Store(&round)
		outcome, failures := "success", 0
		if round.throttle {
			outcome, failures = "throttled", 1
		}
		if round.brokenGzip {
			outcome, failures = "failure", 2
		}
		runClusterScheduleWith(t, db, plan, execute, outcome, failures, runRole)
	}
	before := f.lists.Load()
	dispatchStart := postgresDispatchTime(t, db)
	run(watchRound{expected: "3", next: "5", change: true, reset: true})
	if !fault.replyLost.Load() {
		t.Fatal("watch publication did not lose its commit reply")
	}
	if f.lists.Load() != before+6 {
		t.Fatal("watch bootstrap did not list all five collections")
	}
	dispatchEnd := postgresDispatchTime(t, db)
	var dispatchReport bytes.Buffer
	if err := commands.RunDispatchStats(ctx, []string{"--from", dispatchStart.Format(time.RFC3339Nano),
		"--until", dispatchEnd.Format(time.RFC3339Nano), "--workload-watch", "--schedule-id", strconv.FormatInt(plan, 10),
		"--min-successful-rounds", "1",
		"--expect", "tenant/" + cluster.vendor}, bytes.NewReader(dispatchLog.Bytes()), &dispatchReport); err != nil {
		t.Fatalf("watch controller did not emit usable dispatch evidence: %s %v", dispatchReport.String(), err)
	}
	var dispatch commands.DispatchStatsReport
	if err := json.Unmarshal(dispatchReport.Bytes(), &dispatch); err != nil || !dispatch.ThresholdMet ||
		dispatch.ScheduleID != plan || !dispatch.WorkloadWatch || dispatch.Claims < 1 ||
		dispatch.SuccessfulRounds == nil || *dispatch.SuccessfulRounds != 1 {
		t.Fatalf("unexpected watch dispatch report: %s %v", dispatchReport.String(), err)
	}
	store := inventory.NewStore(db)
	query := inventory.ClusterSnapshotQuery{Tenant: "tenant", Project: "project", Account: cluster.vendor, Region: cluster.region, ID: cluster.id, Limit: 1}
	first, err := store.ReadClusterWorkloads(ctx, actor, query)
	if err != nil || len(first.Workloads) != 1 || first.Workloads[0].Ready == nil || *first.Workloads[0].Ready != 2 {
		t.Fatalf("watch projection missing: %+v err=%v", first, err)
	}
	observing := probe.read(t, "project", "", http.StatusOK)
	if observing.State != "observing" || observing.Snapshot == nil || observing.Snapshot.ID != first.Snapshot ||
		observing.Snapshot.WatchRoundStartedAt == nil || observing.Watch == nil || observing.Watch.LastOutcome != "success" {
		t.Fatalf("published watch has no verified status: %+v", observing)
	}
	run(watchRound{expected: "5", next: "6"})
	verified := probe.read(t, "project", "", http.StatusOK)
	if verified.State != "observing" || verified.Snapshot == nil || verified.Snapshot.ID != observing.Snapshot.ID ||
		!verified.Snapshot.ObservedAt.Equal(observing.Snapshot.ObservedAt) || verified.Snapshot.WatchRoundStartedAt == nil ||
		!verified.Snapshot.WatchRoundStartedAt.After(*observing.Snapshot.WatchRoundStartedAt) {
		t.Fatalf("bookmark did not advance watch verification independently of content: %+v", verified)
	}
	probe.checkCLI(t, first.Snapshot)
	minimumRound := observing.Snapshot.WatchRoundStartedAt.Add(time.Microsecond)
	probe.verifyWatch(t, first.ClusterSnapshotInfo, minimumRound, "", "")
	query.Snapshot, query.Offset = first.Snapshot, first.NextOffset
	second, err := store.ReadClusterWorkloads(ctx, actor, query)
	if err != nil || second.Snapshot != first.Snapshot || !second.ObservedAt.Equal(first.ObservedAt) ||
		len(second.Workloads) != 1 || second.Workloads[0].Name != "payments" || f.lists.Load() != before+6 {
		t.Fatalf("bookmark disturbed a pinned page or triggered list: %+v err=%v", second, err)
	}

	task := controller.Task{Key: inventory.Key{Tenant: "tenant", Account: cluster.vendor, Region: cluster.region, Kind: provider.KubernetesCluster},
		ScheduleKind: controller.WorkloadWatchScheduleKind, TargetID: cluster.id, Provider: cluster.vendor, CredentialRef: workloadRef, CredentialRevision: 1}
	phase.Store(&watchRound{expected: "6", next: "7"})
	stale, err := execute(ctx, task)
	if err != nil {
		t.Fatal(err)
	}
	run(watchRound{expected: "6", next: "8"})
	if err := dbutil.WithTransaction(ctx, db, nil, func(tx *sql.Tx) error { return stale(ctx, tx) }); !errors.Is(err, inventory.ErrStale) {
		t.Fatalf("same-content stale checkpoint replaced the newer cursor: %v", err)
	}
	fault.replyLost.Store(false)
	loseNextWatchCommit.Store(true)
	run(watchRound{expected: "8", throttle: true})
	if !fault.replyLost.Load() || bytes.Count(dispatchLog.Bytes(), []byte(controller.WorkloadWatchRoundFailedEvent)) != 1 {
		t.Fatal("throttled watch did not emit exactly one failed-round event after losing its commit reply")
	}
	checkStoredWorkloadCheckpoint(t, db, plan, "8", true)
	retrying := probe.read(t, "project", "", http.StatusOK)
	if retrying.State != "retrying" || retrying.Watch == nil || retrying.Watch.LastOutcome != "throttled" || retrying.Snapshot == nil {
		t.Fatalf("backoff did not retain the verified snapshot: %+v", retrying)
	}
	probe.verifyWatch(t, first.ClusterSnapshotInfo, minimumRound, "", "watch_round_unverified")
	run(watchRound{expected: "8", next: "9", brokenGzip: true})
	query.Offset = 0
	untouched, err := store.ReadClusterWorkloads(ctx, actor, query)
	if err != nil || untouched.Snapshot != first.Snapshot || !untouched.ObservedAt.Equal(first.ObservedAt) ||
		len(untouched.Workloads) != 1 || untouched.Workloads[0].Ready == nil || *untouched.Workloads[0].Ready != 2 {
		t.Fatalf("truncated gzip changed last published workload snapshot: %+v err=%v", untouched, err)
	}
	if _, err := db.ExecContext(ctx, `WITH activation AS (
		UPDATE cmp_inventory_schedules SET scheduled_at=clock_timestamp()-interval '1 hour' WHERE schedule_id=$1
	)
	UPDATE cmp_cluster_workloads SET refresh_started_at=clock_timestamp()-interval '16 minutes'`, plan); err != nil {
		t.Fatal(err)
	}
	staleStatus := probe.read(t, "project", "", http.StatusOK)
	if staleStatus.State != "stale" || staleStatus.Snapshot == nil || staleStatus.Snapshot.ID != first.Snapshot {
		t.Fatalf("staleness lost the last complete snapshot: %+v", staleStatus)
	}
	if _, err := db.ExecContext(ctx, "UPDATE cmp_inventory_schedules SET enabled=false WHERE schedule_id=$1", plan); err != nil {
		t.Fatal(err)
	}
	paused := probe.read(t, "project", "", http.StatusOK)
	if paused.State != "paused" || paused.Watch == nil || paused.Watch.Enabled {
		t.Fatalf("paused watch did not override stale status: %+v", paused)
	}
	if _, err := db.ExecContext(ctx, "UPDATE cmp_inventory_schedules SET enabled=true WHERE schedule_id=$1", plan); err != nil {
		t.Fatal(err)
	}

	before = f.lists.Load()
	f.mode.Store(workloadChanged)
	run(watchRound{expected: "8", next: "21", relistFrom: "20"})
	if f.lists.Load() != before+2 {
		t.Fatal("expired stream did not list exactly its own collection")
	}
	query.Offset, query.Snapshot = 0, ""
	relisted, err := store.ReadClusterWorkloads(ctx, actor, query)
	if err != nil || len(relisted.Workloads) != 1 || relisted.Workloads[0].Name != "billing-updated" {
		t.Fatalf("re-listed content not published: %+v error=%v", relisted, err)
	}
	checkStoredWorkloadCheckpoint(t, db, plan, "21", false)
	probe.verifyWatch(t, relisted.ClusterSnapshotInfo, retrying.AsOf, "-updated", "")

	before = f.lists.Load()
	f.mode.Store(workloadHealthy)
	run(watchRound{expected: "21", next: "34", relistFrom: "33", relistInternal: true})
	checkStoredWorkloadCheckpoint(t, db, plan, "34", false)
	recovered, err := store.ReadClusterWorkloads(ctx, actor, query)
	if err != nil || len(recovered.Workloads) != 1 || recovered.Workloads[0].Name != "billing" ||
		recovered.Snapshot == relisted.Snapshot || f.lists.Load() != before+2 {
		t.Fatalf("watch compaction boundary did not publish the new collection: %+v, lists=%d error=%v",
			recovered, f.lists.Load()-before, err)
	}
	query.Snapshot = recovered.Snapshot

	phase.Store(&watchRound{})
	if err := refresh(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReadClusterWorkloads(ctx, actor, query); !errors.Is(err, inventory.ErrClusterWorkloadsChanged) {
		t.Fatalf("independent refresh failed to invalidate old pagination: %v", err)
	}
	before = f.lists.Load()
	run(watchRound{expected: "3", next: "11"})
	if f.lists.Load() != before+6 {
		t.Fatal("independent list left a detached watch cursor reusable")
	}
	checkStoredWorkloadCheckpoint(t, db, plan, "11", false)

	query.Snapshot = ""
	oldSnapshot, err := store.ReadClusterWorkloads(ctx, actor, query)
	if err != nil {
		t.Fatal(err)
	}
	var oldVersions []byte
	if err := db.QueryRowContext(ctx, "SELECT watch_versions FROM cmp_cluster_workloads").Scan(&oldVersions); err != nil {
		t.Fatal(err)
	}
	credentials.Token = rotated
	saveWorkloadProfile(t, kubePath, credentials)
	denyRotatedLists.Store(true)
	phase.Store(&watchRound{expected: "11", next: "12"})
	runClusterScheduleWith(t, db, plan, execute, "failure", 1, runRole)
	if rejectedLists.Load() == 0 || rotatedWatches.Load() != 0 {
		t.Fatalf("rotated credential watched the old collection without a complete list: denied=%d watches=%d", rejectedLists.Load(), rotatedWatches.Load())
	}
	var retainedVersions []byte
	if err := db.QueryRowContext(ctx, "SELECT watch_versions FROM cmp_cluster_workloads").Scan(&retainedVersions); err != nil || !bytes.Equal(oldVersions, retainedVersions) {
		t.Fatalf("denied rotation changed the checkpoint: %v", err)
	}
	query.Snapshot = oldSnapshot.Snapshot
	retained, err := store.ReadClusterWorkloads(ctx, actor, query)
	if err != nil || retained.Snapshot != oldSnapshot.Snapshot || !retained.ObservedAt.Equal(oldSnapshot.ObservedAt) {
		t.Fatalf("denied rotation replaced the last complete snapshot: %+v err=%v", retained, err)
	}

	denyRotatedLists.Store(false)
	f.mode.Store(workloadChanged)
	before = f.lists.Load()
	run(watchRound{expected: "3", next: "23"})
	if f.lists.Load() != before+6 || rotatedWatches.Load() != 5 {
		t.Fatalf("authorized credential did not rebuild all five collections: lists=%d watches=%d", f.lists.Load()-before, rotatedWatches.Load())
	}
	checkStoredWorkloadCheckpoint(t, db, plan, "23", false)
	query.Snapshot = ""
	replaced, err := store.ReadClusterWorkloads(ctx, actor, query)
	if err != nil || replaced.Snapshot == oldSnapshot.Snapshot || len(replaced.Workloads) != 1 || replaced.Workloads[0].Name != "billing-updated" {
		t.Fatalf("new credential did not publish the newly listed work: %+v error=%v", replaced, err)
	}

	phase.Store(&watchRound{expected: "23", next: "24"})
	previousGeneration, err := execute(ctx, task)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1
		WHERE (tenant_id,account_id)=('tenant',$1)`, cluster.vendor); err != nil {
		t.Fatal(err)
	}
	if err := dbutil.WithTransaction(ctx, db, nil, func(tx *sql.Tx) error { return previousGeneration(ctx, tx) }); !errors.Is(err, inventory.ErrStale) {
		t.Fatalf("previous credential generation still published after rotation: %v", err)
	}
	if _, err := store.ReadClusterWorkloads(ctx, actor, query); !errors.Is(err, inventory.ErrClusterWorkloadsNotFound) {
		t.Fatalf("previous credential generation remained visible: %v", err)
	}
	probe.read(t, "project", "", http.StatusNotFound)
}

func writeTruncatedWatch(t *testing.T, w http.ResponseWriter, version string) {
	t.Helper()
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if err := json.NewEncoder(writer).Encode(map[string]any{"type": "MODIFIED", "object": map[string]any{
		"kind": "Deployment", "apiVersion": "apps/v1",
		"metadata": map[string]string{"uid": "uid-billing", "name": "billing", "namespace": "allowed", "resourceVersion": version},
		"status":   map[string]int{"readyReplicas": 99},
	}}); err != nil {
		t.Error(err)
	}
	if err := writer.Close(); err != nil {
		t.Error(err)
		return
	}
	w.Header().Set("Content-Encoding", "gzip")
	if _, err := w.Write(compressed.Bytes()[:compressed.Len()-1]); err != nil {
		t.Error(err)
	}
}

func checkStoredWorkloadCheckpoint(t *testing.T, db *sql.DB, plan int64, want string, throttled bool) {
	t.Helper()
	var raw []byte
	var healthyDelay bool
	if err := db.QueryRowContext(t.Context(), `SELECT watch_versions,
		CASE WHEN $2::boolean THEN next_at>=last_finished_at+interval '37 seconds'
		ELSE next_at<last_finished_at+interval '2 seconds' END
		FROM cmp_cluster_workloads CROSS JOIN cmp_inventory_schedules WHERE schedule_id=$1`,
		plan, throttled).Scan(&raw, &healthyDelay); err != nil {
		t.Fatal(err)
	}
	var versions []provider.WorkloadVersion
	if err := json.Unmarshal(raw, &versions); err != nil || len(versions) != 5 || !healthyDelay {
		t.Fatalf("invalid persisted workload versions or retry delay: versions=%s delay=%s err=%v", raw, strconv.FormatBool(healthyDelay), err)
	}
	for _, version := range versions {
		if version.Kind == "Deployment" && version.Namespace == "allowed" && version.Version == want {
			return
		}
	}
	t.Fatalf("missing durable deployment cursor %q", want)
}
