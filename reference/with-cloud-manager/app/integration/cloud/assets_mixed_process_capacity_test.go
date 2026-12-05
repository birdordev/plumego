package cloudtest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/inventory"
)

const mixedAssetCapacityBinaryEnv = "CLOUD_MANAGER_TEST_MIXED_ASSET_CAPACITY_BINARY"
const mixedCapacityAssetPath = "/v1/tenants/bench/projects/ops/assets"
const mixedCapacityPeerRoot = "/v1/tenants/exports/projects/heavy"

func TestAcceptanceMixedAssetCapacityWithCandidateProcesses(t *testing.T) {
	binary := os.Getenv(mixedAssetCapacityBinaryEnv)
	if binary == "" {
		t.Skip("未配置混合容量验收的候选程序")
	}
	requireAssetCapacity(t)
	revision := cleanProcessRevision(t, binary)
	db := dbtest.Open(t)
	seedAssetCapacity(t, db)
	seedAssetCapacityIsolation(t, db)
	seedExportPressureTenant(t, db)
	scopes := prepareMixedCapacityScopes(t, db)
	workload := mixedCapacityWorkload(t, revision, scopes)
	dsn := testSchemaProcessDSN(t, db)
	first := startRolloutAPI(t, binary, dsn, rolloutAddress(t))
	first.waitProbe(t, "/readyz", http.StatusOK)
	second := startRolloutAPI(t, binary, dsn, rolloutAddress(t))
	second.waitProbe(t, "/readyz", http.StatusOK)

	ingress := newMixedCapacityIngress(len(workload.Cases), first.address, second.address)
	server := httptest.NewServer(ingress)
	defer server.Close()
	stopInventory := startMixedCapacityInventory(t, db, ingress.started)
	defer stopInventory()
	result := runMixedCapacityCLI(t, binary, server.URL, workload)
	stopInventory()
	checkMixedCapacityResult(t, db, ingress, result, revision)
}

type mixedCapacityIngress struct {
	backends   [2]*httputil.ReverseProxy
	requests   atomic.Uint64
	assets     atomic.Int32
	peerCSV    atomic.Uint32
	peerCMDB   atomic.Uint32
	preflights int32
	started    chan struct{}
}

func newMixedCapacityIngress(preflights int, first, second string) *mixedCapacityIngress {
	ingress := &mixedCapacityIngress{preflights: int32(preflights), started: make(chan struct{})}
	for i, origin := range [2]string{first, second} {
		ingress.backends[i] = httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: origin})
	}
	return ingress
}

func (p *mixedCapacityIngress) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	index := p.requests.Add(1) - 1
	if r.Method == http.MethodGet {
		switch r.URL.Path {
		case mixedCapacityAssetPath:
			if p.assets.Add(1) == p.preflights+1 {
				close(p.started)
			}
		case mixedCapacityPeerRoot + largeCSVExport:
			index = uint64(p.peerCSV.Add(1) - 1)
		case mixedCapacityPeerRoot + cmdbSnapshotExport:
			index = uint64(p.peerCMDB.Add(1) - 1)
		}
	}
	p.backends[index%2].ServeHTTP(w, r)
}

func prepareMixedCapacityScopes(t *testing.T, db *sql.DB) []inventory.FreshnessScopeKey {
	t.Helper()
	execFreshness(t, db, `UPDATE cmp_inventory_scopes SET completed_credential_revision=credential_revision WHERE tenant_id='bench';
		INSERT INTO cmp_inventory_schedules(tenant_id,account_id,region,kind,next_at,interval_seconds)
		SELECT tenant_id,account_id,region,kind,clock_timestamp()+interval '10 minutes',60
		FROM cmp_inventory_scopes WHERE tenant_id IN ('bench','outside')`)
	rows, err := db.QueryContext(t.Context(), `SELECT a.provider,s.account_id,s.region,s.kind
		FROM cmp_inventory_schedules AS s JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
		WHERE a.tenant_id='bench' AND a.project_id IN ('ops','shared')
		ORDER BY a.provider,s.account_id,s.region,s.kind`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var scopes []inventory.FreshnessScopeKey
	for rows.Next() {
		var key inventory.FreshnessScopeKey
		if err := rows.Scan(&key.Provider, &key.Account, &key.Region, &key.Kind); err != nil {
			t.Fatal(err)
		}
		scopes = append(scopes, key)
	}
	if err := rows.Err(); err != nil || len(scopes) != 196 {
		t.Fatalf("批准范围应包含 196 项，实际 %d 项: %v", len(scopes), err)
	}
	return scopes
}

func mixedCapacityWorkload(t *testing.T, revision string, scopes []inventory.FreshnessScopeKey) commands.AssetCapacityManifest {
	t.Helper()
	workload, _, err := commands.ReadAssetCapacityManifest(bytes.NewReader(exportPressureWorkload(t, revision)), "bench", "ops")
	if err != nil {
		t.Fatal(err)
	}
	workload.Cases = append(workload.Cases,
		commands.AssetCapacityQueryCase{Name: "account", Kind: "instance", Account: "account-50", Limit: 50, ExpectedItems: new(50)},
		commands.AssetCapacityQueryCase{Name: "shared", Kind: "instance", Account: "account-48", Limit: 50, ExpectedItems: new(50),
			AllowedProjects: []string{"shared"}},
		commands.AssetCapacityQueryCase{Name: "empty", Kind: "instance", Search: "no-such-asset", Limit: 50, ExpectedItems: new(0)},
	)
	workload.Cases[1].RequiredAsset = &commands.AssetCapacityIdentity{Project: "ops", Account: "account-50", Region: "region-4", ID: "i-00500"}
	workload.Inventory = &commands.AssetCapacityInventoryManifest{IntervalSeconds: 2, Scopes: scopes}
	return workload
}

func startMixedCapacityInventory(t *testing.T, db *sql.DB, started <-chan struct{}) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		select {
		case <-ctx.Done():
			done <- nil
		case <-started:
			done <- runMixedCapacityInventory(ctx, db)
		}
	}()
	stop := sync.OnceFunc(func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("混合负载的盘点调度失效: %v", err)
		}
	})
	t.Cleanup(stop)
	return stop
}

func runMixedCapacityInventory(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `WITH ordered AS (
			SELECT schedule_id,row_number() OVER (ORDER BY region,account_id,tenant_id) AS position
			FROM cmp_inventory_schedules
		) UPDATE cmp_inventory_schedules AS s
		SET next_at=statement_timestamp()+(ordered.position-1)*interval '125 milliseconds'
		FROM ordered WHERE s.schedule_id=ordered.schedule_id`)
	if err != nil {
		return err
	}
	const replicas = 4
	var workers sync.WaitGroup
	errs := make(chan error, replicas)
	for range replicas {
		workers.Go(func() {
			errs <- controller.NewStore(db).Run(ctx, assetCapacityScan(inventory.NewStore(db)))
		})
	}
	workers.Wait()
	for range replicas {
		err = errors.Join(err, <-errs)
	}
	return err
}

func runMixedCapacityCLI(t *testing.T, binary, base string, workload commands.AssetCapacityManifest) commands.AssetCapacityEvidence {
	t.Helper()
	input, err := json.Marshal(workload)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "governance", "asset-capacity", "bench", "ops")
	cmd.Env = append(rolloutProcessEnv("", ""), "CLOUD_MANAGER_API_URL="+base,
		"CLOUD_MANAGER_API_TOKEN="+assetCapacityToken, "CLOUD_MANAGER_PEER_API_TOKEN="+exportPressureToken)
	cmd.Stdin = bytes.NewReader(input)
	output, runErr := cmd.Output()
	var report commands.AssetCapacityEvidence
	if err := json.Unmarshal(output, &report); err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](runErr); ok {
			t.Fatalf("容量命令未返回报告: %v: %s", runErr, bytes.TrimSpace(exit.Stderr))
		}
		t.Fatalf("容量命令未返回报告: %v: %v", runErr, err)
	}
	for _, sample := range report.Cases {
		t.Logf("query %s scheduled=%d succeeded=%d failed=%d dropped=%d p95=%.2fms",
			sample.Name, sample.Scheduled, sample.Succeeded, sample.Failed, sample.Dropped, sample.P95MS)
	}
	if runErr != nil || !report.ThresholdMet {
		t.Fatalf("真实候选二进制的联合容量验收失败: %v\n%s", runErr, output)
	}
	return report
}

func checkMixedCapacityResult(t *testing.T, db *sql.DB, ingress *mixedCapacityIngress, result commands.AssetCapacityEvidence, revision string) {
	t.Helper()
	if result.StartedAt == nil || len(result.Cases) != 6 || result.Inventory == nil || !result.Inventory.ThresholdMet || len(result.Inventory.Rounds) < 3 ||
		result.ExportPressure == nil || !result.ExportPressure.ThresholdMet || len(result.ExportPressure.Attempts) != 6 ||
		result.APIRevisionEvidence == nil || result.APIRevisionEvidence.Revision != revision ||
		result.APIRevisionEvidence.Unverified != 0 || result.APIRevisionEvidence.Matched < 6000 ||
		ingress.assets.Load() != 6006 || ingress.peerCSV.Load() != 2 || ingress.peerCMDB.Load() != 2 {
		t.Fatal("混合负载缺少查询、盘点、跨副本导出或构建版本证据")
	}
	for _, sample := range result.Cases {
		if sample.Scheduled != 1000 || sample.Succeeded != 1000 || sample.P95MS <= 0 || sample.P95MS > 250 {
			t.Errorf("查询组未达标: %+v", sample)
		}
	}
	checkAssetCapacityInventory(t, db, result.StartedAt.Add(assetCapacityWindow))
	for _, attempt := range result.ExportPressure.Attempts {
		t.Logf("export %s status=%d elapsed=%s", attempt.Name, attempt.Status, attempt.FinishedAt.Sub(attempt.StartedAt).Round(time.Millisecond))
		if attempt.Status != http.StatusOK {
			continue
		}
		var overlap int
		if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_inventory_scopes
			WHERE tenant_id='bench' AND completed_at BETWEEN $1 AND $2`, attempt.StartedAt, attempt.FinishedAt).Scan(&overlap); err != nil {
			t.Fatal(err)
		}
		if overlap == 0 {
			t.Errorf("导出 %s 未与实际盘点提交重叠", attempt.Name)
		}
	}
}
