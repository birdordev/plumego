package cloudtest

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptanceCloudManagerInventoryRolloutAndRollback(t *testing.T) {
	baseline := os.Getenv("CLOUD_MANAGER_TEST_INVENTORY_ROLLOUT_BASELINE")
	candidate := os.Getenv("CLOUD_MANAGER_TEST_INVENTORY_ROLLOUT_CANDIDATE")
	if baseline == "" && candidate == "" {
		t.Skip("provide two cloud-manager binaries for the inventory rollout drill")
	}
	if runtime.GOOS != "linux" {
		t.Fatal("inventory process rollout requires Linux certificate-file trust")
	}
	baseInfo, baseErr := os.Stat(baseline)
	candidateInfo, candidateErr := os.Stat(candidate)
	if baseErr != nil || candidateErr != nil || os.SameFile(baseInfo, candidateInfo) {
		t.Fatalf("inventory rollout requires distinct binaries: baseline=%v candidate=%v", baseErr, candidateErr)
	}
	for _, fixture := range databaseInventoryFixtures() {
		t.Run(fixture.command, func(t *testing.T) {
			t.Parallel()
			exerciseInventoryRollout(t, baseline, candidate, fixture)
		})
	}
}

func exerciseInventoryRollout(t *testing.T, baseline, candidate string, fixture *databaseFixture) {
	t.Helper()
	primary, _, _ := newPITRClusters(t)
	db := primary.start(t)
	rolloutMigrate(t, baseline, primary.dsn())
	requireInventoryRolloutMigrations(t, db, 0)
	pitrExec(t, db, `INSERT INTO cmp_tenants VALUES ('tenant');
		INSERT INTO cmp_projects VALUES ('tenant','project');`)
	seedRolloutAuditReader(t, db)
	const ref = "fixture/inventory-rollout"
	pitrExec(t, db, `INSERT INTO cmp_cloud_accounts(tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
		VALUES ('tenant',$1,'project',$1,$2,$3,'read_only')`, fixture.vendor, ref, fixture.remoteIdentity())

	scan := inventoryRolloutScanner(t, primary.dsn(), ref, fixture)
	originalAPI := startRolloutAPI(t, baseline, primary.dsn(), rolloutAddress(t))
	originalAPI.credential = rolloutAuditToken
	originalAPI.waitProbe(t, "/readyz", http.StatusOK)
	filter := "?kind=database-instance&account=" + fixture.vendor + "&limit=100"
	assetPath := rolloutProject + "/assets" + filter

	fixture.lateMode.Store(1)
	scan(baseline, "provider failure: throttled")
	oldProgress := readInventoryRolloutCheckpoint(t, db, fixture.vendor)
	if !oldProgress.running || oldProgress.cursor != "0:50:51" || fixture.firstReads.Load() != 1 {
		t.Fatalf("baseline did not retain the first page: %+v", oldProgress)
	}

	probes := rolloutMigrateWithReads(t, originalAPI, candidate, primary.dsn(), assetPath)
	requireInventoryRolloutMigrations(t, db, 2)
	if migrated := readInventoryRolloutCheckpoint(t, db, fixture.vendor); migrated != oldProgress {
		t.Fatalf("migration changed inventory progress: %+v to %+v", oldProgress, migrated)
	}
	newAPI := startRolloutAPI(t, candidate, primary.dsn(), rolloutAddress(t))
	newAPI.credential = rolloutAuditToken
	newAPI.waitProbe(t, "/readyz", http.StatusOK)
	fixture.lateMode.Store(0)
	scan(candidate, "")
	assertInventoryRolloutResume(t, db, fixture, oldProgress, 1)

	fixture.lateMode.Store(1)
	scan(candidate, "provider failure: throttled")
	newProgress := readInventoryRolloutCheckpoint(t, db, fixture.vendor)
	if !newProgress.running || newProgress.cursor != oldProgress.cursor || newProgress.generation != oldProgress.generation+1 {
		t.Fatalf("candidate did not start a new resumable scan: %+v", newProgress)
	}
	fixture.lateMode.Store(0)
	scan(baseline, "")
	assertInventoryRolloutResume(t, db, fixture, newProgress, 2)

	fixture.missing.Store(true)
	scan(candidate, "")
	assertInventoryRolloutAsset(t, newAPI, assetPath, fixture.id, "missing_candidate")
	fixture.observation.Store(2)
	scan(candidate, "", fixture.id)
	assertInventoryRolloutAsset(t, newAPI, assetPath, fixture.id, "")
	newAPI.stop()
	scan(baseline, "")
	assertInventoryRolloutAsset(t, originalAPI, assetPath, fixture.id, "")

	fixture.missing.Store(false)
	scan(baseline, "")
	assertInventoryRolloutAsset(t, originalAPI, assetPath, fixture.id, "observed")
	history := decodeRollout[inventory.Changes](t, originalAPI, http.MethodGet, rolloutProject+"/assets/changes"+filter, "", nil, http.StatusOK)
	var removed, restored int
	for _, change := range history.Items {
		if change.AssetID == fixture.id {
			switch change.Action {
			case "removed":
				removed++
			case "restored":
				restored++
			}
		}
	}
	if removed != 1 || restored != 1 {
		t.Fatalf("rollback changed inventory history: removed=%d restored=%d", removed, restored)
	}
	t.Logf("inventory rollout: baseline read probes=%d, both checkpoint handovers retained generation and cursor, removal and restoration recorded once", probes)
}

type inventoryRolloutCheckpoint struct {
	cursor            string
	generation        int64
	revision          int64
	completedRevision sql.NullInt64
	running           bool
}

func readInventoryRolloutCheckpoint(t *testing.T, db *sql.DB, account string) inventoryRolloutCheckpoint {
	t.Helper()
	var checkpoint inventoryRolloutCheckpoint
	err := db.QueryRowContext(t.Context(), `SELECT cursor,generation,credential_revision,completed_credential_revision,running
		FROM cmp_inventory_scopes WHERE (tenant_id,account_id,kind)=('tenant',$1,'database-instance')`, account).
		Scan(&checkpoint.cursor, &checkpoint.generation, &checkpoint.revision, &checkpoint.completedRevision, &checkpoint.running)
	if err != nil {
		t.Fatal(err)
	}
	return checkpoint
}

func requireInventoryRolloutMigrations(t *testing.T, db *sql.DB, want int) {
	t.Helper()
	var applied int
	err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_migrations WHERE version IN
		('0238_inventory_page_write_id','0239_inventory_missing_confirmation')`).Scan(&applied)
	if err != nil || applied != want {
		t.Fatalf("inventory migrations applied=%d want=%d error=%v", applied, want, err)
	}
}

func assertInventoryRolloutResume(t *testing.T, db *sql.DB, fixture *databaseFixture, before inventoryRolloutCheckpoint, wantReads int32) {
	t.Helper()
	after := readInventoryRolloutCheckpoint(t, db, fixture.vendor)
	if after.running || after.cursor != "" || after.generation != before.generation || after.revision != before.revision ||
		!after.completedRevision.Valid || after.completedRevision.Int64 != after.revision || fixture.firstReads.Load() != wantReads {
		t.Fatalf("inventory resumed incorrectly: before=%+v after=%+v first_reads=%d want=%d", before, after, fixture.firstReads.Load(), wantReads)
	}
}

func assertInventoryRolloutAsset(t *testing.T, api rolloutAPI, path, id, want string) {
	t.Helper()
	assets := decodeRollout[inventory.Assets](t, api, http.MethodGet, path, "", nil, http.StatusOK)
	state := ""
	for _, asset := range assets.Items {
		if asset.ID == id {
			state = asset.State
			break
		}
	}
	if state != want {
		t.Fatalf("asset state=%q want=%q", state, want)
	}
}

func inventoryRolloutScanner(t *testing.T, dsn, ref string, fixture *databaseFixture) func(string, string, ...string) {
	t.Helper()
	profile := cloud.PublicCloudProfile{Ref: ref, Config: publiccloud.Config{
		Regions: []string{fixture.region}, AccountID: fixture.account,
	}}
	var hosts []string
	switch fixture.vendor {
	case provider.TencentCVM:
		hosts = []string{"sts.tencentcloudapi.com", "cdb.tencentcloudapi.com", "postgres.tencentcloudapi.com", "sqlserver.tencentcloudapi.com"}
		profile.AccessKeyID, profile.AccessKeySecret, profile.SecurityToken = fixtureLaunchKey, fixtureLaunchSecret, fixtureLaunchSession
	case provider.AlibabaECS:
		hosts = []string{"sts.aliyuncs.com", "rds.aliyuncs.com"}
		profile.AccessKeyID, profile.AccessKeySecret, profile.SecurityToken = fixtureLaunchKey, fixtureLaunchSecret, fixtureLaunchSession
	case provider.HuaweiECS:
		hosts = []string{"iam.myhuaweicloud.com", "rds." + fixture.region + ".myhuaweicloud.com"}
		profile.ProjectID, profile.IAMToken = fixtureHuaweiProject, fixtureHuaweiIAM
	}
	data, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "profile.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	env := rolloutProviderProcessEnv(t, dsn, hosts, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.serveDatabase(t, w, r)
	}))
	scanArgs := []string{"scan-" + fixture.command, "tenant", fixture.vendor, fixture.region, "database-instance"}
	_, variable := cloud.PublicCloudCommand(scanArgs[0])
	env = append(env, variable+"="+path)
	return func(binary, wantError string, tail ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, append(slices.Clone(scanArgs), tail...)...)
		cmd.Env = env
		output, err := cmd.CombinedOutput()
		if wantError != "" && err != nil && strings.TrimSpace(string(output)) == wantError {
			return
		}
		if err != nil || wantError != "" {
			t.Fatalf("inventory process: expected error %q, got %v: %s", wantError, err, output)
		}
	}
}
