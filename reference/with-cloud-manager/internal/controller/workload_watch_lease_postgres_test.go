package controller

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceWorkloadWatchRejectsExpiredPublicationBehindLocks(t *testing.T) {
	for _, tc := range []struct{ name, lockSQL string }{
		{"schedule lock", `SELECT schedule_id FROM cmp_inventory_schedules WHERE schedule_id=$1 FOR UPDATE`},
		{"workload lock", `SELECT w.scope_id FROM cmp_cluster_workloads AS w JOIN cmp_inventory_schedules AS s
			ON s.target_id=w.external_id WHERE s.schedule_id=$1 FOR UPDATE OF w`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), dbtest.Open(t)
			for _, migrate := range []func(context.Context, *sql.DB) error{identity.Migrate, inventory.Migrate, Migrate} {
				if err := migrate(ctx, db); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := db.ExecContext(ctx, `INSERT INTO cmp_tenants VALUES ('tenant');
				INSERT INTO cmp_projects VALUES ('tenant','project');
				INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
				VALUES ('tenant','account','project','tencent-cvm','profiles/reader','fixture-remote','read_only');
				INSERT INTO cmp_inventory_schedules (tenant_id,account_id,region,kind,target_id,interval_seconds)
				VALUES ('tenant','account','ap-guangzhou','kubernetes-workload-watch','cluster',60);
				INSERT INTO cmp_inventory_scopes (tenant_id,account_id,region,kind,credential_revision,lease_until)
				VALUES ('tenant','account','ap-guangzhou','kubernetes-cluster',1,clock_timestamp());
				INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation,kubernetes_cluster)
				SELECT scope_id,'cluster','cluster','running',1,'{}'::jsonb FROM cmp_inventory_scopes`); err != nil {
				t.Fatal(err)
			}
			var rounds []WorkloadWatchRoundObservation
			store := NewStore(db).WithWorkloadWatchRoundObserver(func(event WorkloadWatchRoundObservation) {
				rounds = append(rounds, event)
			})
			assets := inventory.NewStore(db)
			claim := func() job {
				t.Helper()
				j, err := store.claim(ctx, time.Minute, workloadWatchPool)
				if err != nil {
					t.Fatal(err)
				}
				return j
			}
			observe := func(j job, from, next, name string) Publish {
				t.Helper()
				publish, err := assets.PrepareClusterWorkloadWatch(ctx, j.task.Key, j.task.TargetID, j.task.CredentialRevision, [32]byte{1},
					func(_ context.Context, prior provider.WorkloadObservation) (provider.WorkloadObservation, error) {
						if (from == "" && len(prior.Versions) != 0) ||
							(from != "" && (len(prior.Versions) != 1 || prior.Versions[0].Version != from)) {
							t.Fatalf("watch did not resume from the committed bookmark %q: %+v", from, prior.Versions)
						}
						return provider.WorkloadObservation{
							Items:    []provider.ClusterWorkload{{UID: "deployment", Namespace: "app", Kind: "Deployment", Name: name}},
							Versions: []provider.WorkloadVersion{{Namespace: "app", Kind: "Deployment", Version: next}},
						}, nil
					})
				if err != nil {
					t.Fatal(err)
				}
				return publish
			}
			baseline := claim()
			if err := store.finish(ctx, baseline, attemptResult{outcome: "success"}, observe(baseline, "", "100", "initial")); err != nil {
				t.Fatal(err)
			}
			before := readWorkloadPublication(t, db, baseline.id)
			if len(rounds) != 1 || rounds[0].ScheduleID != baseline.id || rounds[0].Fence != baseline.fence ||
				!rounds[0].FinishedAt.Equal(before.finished) || rounds[0].CommittedBy.Before(rounds[0].FinishedAt) {
				t.Fatalf("initial committed round did not match stored completion: %+v", rounds)
			}
			stale := claim()
			publish := observe(stale, "100", "101", "late")
			assertLateWorkloadPublicationRejected(t, store, stale, tc.lockSQL, publish)
			if len(rounds) != 1 {
				t.Fatalf("a rolled back watch publication produced completion evidence: %+v", rounds)
			}
			if got := readWorkloadPublication(t, db, stale.id); got != before {
				t.Fatalf("stale publication did not roll back plan and snapshot: got %+v want %+v", got, before)
			}
			current := claim()
			if current.fence <= stale.fence {
				t.Fatal("replacement did not advance the schedule fence")
			}
			if err := store.finish(ctx, current, attemptResult{outcome: "success", delay: time.Minute}, observe(current, "100", "102", "recovered")); err != nil {
				t.Fatal(err)
			}
			got := readWorkloadPublication(t, db, current.id)
			if got.version != "102" || got.name != "recovered" || got.snapshot == before.snapshot || !got.finished.After(before.finished) {
				t.Fatalf("valid takeover did not publish all its state: %+v", got)
			}
			if len(rounds) != 2 || rounds[1].Fence != current.fence || !rounds[1].FinishedAt.Equal(got.finished) ||
				rounds[1].CommittedBy.Before(rounds[1].FinishedAt) {
				t.Fatalf("takeover did not emit exactly one committed round: %+v", rounds)
			}
			saved := rounds[1].Snapshot
			workloads := []provider.ClusterWorkload{{Namespace: "app", Kind: "Deployment", Name: "recovered", UID: "deployment"}}
			if saved == nil || saved.ID != got.snapshot || !saved.ObservedAt.Equal(got.observed) ||
				saved.IdentitiesSHA256 != inventory.WorkloadIdentitiesDigest(workloads) {
				t.Fatalf("round evidence did not match the published snapshot: %+v", saved)
			}
		})
	}
}

type workloadPublication struct {
	snapshot, version, name string
	finished, observed      time.Time
}

func readWorkloadPublication(t *testing.T, db *sql.DB, schedule int64) workloadPublication {
	t.Helper()
	var out workloadPublication
	err := db.QueryRowContext(t.Context(), `SELECT w.snapshot_id,w.watch_versions->0->>'version',w.workloads->0->>'name',
		s.last_finished_at,w.observed_at FROM cmp_cluster_workloads AS w JOIN cmp_inventory_schedules AS s
		ON s.target_id=w.external_id WHERE s.schedule_id=$1`, schedule).
		Scan(&out.snapshot, &out.version, &out.name, &out.finished, &out.observed)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func assertLateWorkloadPublicationRejected(t *testing.T, store Store, j job, lockSQL string, publish Publish) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	var expiry time.Time
	if err := store.db.QueryRowContext(ctx, `UPDATE cmp_inventory_schedules SET lease_until=clock_timestamp()+interval '2 seconds'
		WHERE schedule_id=$1 RETURNING lease_until`, j.id).Scan(&expiry); err != nil {
		t.Fatal(err)
	}
	lock, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Rollback() }()
	var locked int64
	if err := lock.QueryRowContext(ctx, lockSQL, j.id).Scan(&locked); err != nil {
		t.Fatal(err)
	}
	var blocker int
	if err := lock.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&blocker); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- store.finish(ctx, j, attemptResult{outcome: "success", delay: time.Minute}, publish) }()
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for {
		var waiting bool
		if err := store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)))`,
			blocker).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("watch publication did not wait for the held row: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-poll.C:
		}
	}
	if _, err := lock.ExecContext(ctx, `SELECT pg_sleep_until($1)`, expiry); err != nil {
		t.Fatal(err)
	}
	if err := lock.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, ErrStale) {
		t.Fatalf("expired watch committed after the lock was released: %v", err)
	}
}
