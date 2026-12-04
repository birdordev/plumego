package cloudtest

import (
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"with-cloud-manager/internal/provider/kubernetes"
)

const rotatedLiveKubernetesTokenEnv = "CLOUD_MANAGER_TEST_KUBERNETES_SITE_ROTATED_TOKEN_FILE"

func TestAcceptanceLiveKubernetesSiteTokenFileRotation(t *testing.T) {
	rotatedPath := os.Getenv(rotatedLiveKubernetesTokenEnv)
	if rotatedPath == "" {
		t.Skip("no second short-lived reader token configured")
	}
	fixture := loadLiveKubernetesFixture(t)
	rotated, err := fixture.Reader.WithBearerCredential("", rotatedPath, fixture.Reader.ServiceAccount)
	if err != nil || fixture.Reader.Token == rotated.Token {
		t.Fatal("expected a second valid short-lived reader token")
	}
	root := t.TempDir()
	path := filepath.Join(root, "token")
	if err := os.Symlink("..data/token", path); err != nil {
		t.Fatal(err)
	}
	writeLiveTokenProjection(t, root, "..initial", fixture.Reader.Token)
	cfg := fixture.Reader
	cfg.Token, cfg.TokenFile = "", path
	firstBinding := liveTokenWatchBinding(t, cfg)
	db, api, schedule, execute := prepareLiveKubernetesWatch(t, cfg)
	workloads := siteWorkloadURL(cfg.IdentityUID)

	stop := startLiveKubernetesWatch(t, db, execute)
	defer stop()
	waitLiveTokenWatchBinding(t, db, schedule.ID, cfg.IdentityUID, firstBinding)
	before := readSiteWorkloads(t, api, workloads, http.StatusOK)
	if len(before.Workloads) == 0 || before.Snapshot == "" {
		t.Fatal("live cluster did not publish an initial workload snapshot")
	}

	writeLiveTokenProjection(t, root, "..invalid", "invalid token contents")
	execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=clock_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, schedule.ID)
	waitSiteScheduleOutcome(t, db, schedule.ID, "failure")
	if current := readSiteWorkloads(t, api, workloads, http.StatusOK); current.Snapshot != before.Snapshot {
		t.Fatal("unreadable credentials replaced the last complete workload snapshot")
	}
	if cfg.ServiceAccount != nil {
		writeLiveTokenProjection(t, root, "..wrong-service-account", fixture.WriterToken)
		execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=clock_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, schedule.ID)
		waitSiteScheduleOutcome(t, db, schedule.ID, "failure")
		var reason string
		err := db.QueryRowContext(t.Context(), `SELECT last_failure_reason FROM cmp_inventory_schedules WHERE schedule_id=$1::bigint`, schedule.ID).Scan(&reason)
		if err != nil || reason != "unauthorized" {
			t.Fatalf("replaced ServiceAccount failure reason = %q, error = %v", reason, err)
		}
		if current := readSiteWorkloads(t, api, workloads, http.StatusOK); current.Snapshot != before.Snapshot {
			t.Fatal("credentials for a different ServiceAccount replaced the last complete workload snapshot")
		}
	}

	writeLiveTokenProjection(t, root, "..rotated", rotated.Token)
	nextBinding := liveTokenWatchBinding(t, cfg)
	if nextBinding == firstBinding {
		t.Fatal("rotated projected token kept the old watch binding")
	}
	execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=clock_timestamp() WHERE schedule_id=$1::bigint`, schedule.ID)
	waitLiveTokenWatchBinding(t, db, schedule.ID, cfg.IdentityUID, nextBinding)
	if current := readSiteWorkloads(t, api, workloads, http.StatusOK); current.Snapshot != before.Snapshot {
		t.Fatal("rotating the credentials changed the snapshot despite identical workload inventory")
	}
}

func liveTokenWatchBinding(t *testing.T, cfg kubernetes.Config) [32]byte {
	t.Helper()
	client, err := kubernetes.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	return client.ObservationBinding()
}

func waitLiveTokenWatchBinding(t *testing.T, db *sql.DB, schedule, cluster string, expected [32]byte) {
	t.Helper()
	pitrWait(t, "live Kubernetes watch using the expected projected credential", func(ctx context.Context) (bool, error) {
		var binding []byte
		var revision int64
		err := db.QueryRowContext(ctx, `SELECT w.watch_binding,w.credential_revision
			FROM cmp_cluster_workloads AS w JOIN cmp_inventory_scopes AS scope USING(scope_id)
			JOIN cmp_inventory_schedules AS plan USING(tenant_id,account_id,region)
			WHERE plan.schedule_id=$1::bigint AND plan.last_outcome='success' AND w.external_id=$2`, schedule, cluster).
			Scan(&binding, &revision)
		return err == nil && revision == 2 && bytes.Equal(binding, expected[:]), err
	})
}

func writeLiveTokenProjection(t *testing.T, root, version, token string) {
	t.Helper()
	if err := os.Mkdir(filepath.Join(root, version), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, version, "token"), []byte(strings.TrimSuffix(token, "\n")), 0600); err != nil {
		t.Fatal(err)
	}
	next := filepath.Join(root, "..next")
	if err := os.Symlink(version, next); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, filepath.Join(root, "..data")); err != nil {
		t.Fatal(err)
	}
}
