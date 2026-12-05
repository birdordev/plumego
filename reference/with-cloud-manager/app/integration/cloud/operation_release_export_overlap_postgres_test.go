package cloudtest

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const signedOverlapPeerToken = "fixture-signed-overlap-peer-reader"

func TestAcceptancePriorityCloudSignedExportPublicationOverlap(t *testing.T) {
	targets := priorityRolloutTargets()
	for _, target := range targets {
		t.Run(target.provider, func(t *testing.T) { exerciseSignedExportPublicationOverlap(t, 1, target) })
	}
	t.Run("three-clouds", func(t *testing.T) {
		exerciseSignedExportPublicationOverlap(t, len(targets), targets...)
	})
	t.Run("three-clouds-partial-admission", func(t *testing.T) {
		exerciseSignedExportPublicationOverlap(t, 1, targets...)
	})
}

type signedOverlapScope struct {
	fixture *powerFixture
	parked  string
}

func exerciseSignedExportPublicationOverlap(t *testing.T, activeAccounts int, targets ...rolloutPowerTarget) {
	t.Helper()
	db := dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	scopes, since := seedSignedOverlapScopes(t, db, targets)
	active := scopes[:activeAccounts]
	var receiptArchive *signedCapacityReceiptArchive
	if len(active) > 1 {
		receiptArchive = startSignedCapacityReceiptArchive(t, db)
	}
	seedSignedOverlapPeer(t, db, scopes[0].fixture)
	seedRolloutAuditReader(t, db)
	api, cmdbAPI := pitrAPI(t, db), pitrAPI(t, db)
	for _, scope := range active {
		releaseRolloutEditor(t, api, scope.fixture.provider, scope.fixture.region)(`"0"`, "start")
	}
	revision := strings.Repeat("a", 40)
	startSignedOverlapWorkers(t, db, active, revision)
	csvPhase, cmdbPhase := newSignedOverlapPhase(), newSignedOverlapPhase()
	csvAccepted := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(models.BuildRevisionHeader, revision)
		if strings.HasSuffix(r.URL.Path, cmdbSnapshotExport) {
			if r.Method == http.MethodGet {
				select {
				case <-csvAccepted:
				case <-r.Context().Done():
					return
				}
				w = &signedOverlapWriter{ResponseWriter: w, phase: cmdbPhase, ctx: r.Context()}
			}
			cmdbAPI.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, largeCSVExport) {
			w = &signedOverlapWriter{ResponseWriter: w, phase: csvPhase, ctx: r.Context()}
		}
		api.ServeHTTP(w, r)
	}))
	defer server.Close()
	from := time.Now().UTC().Add(2 * time.Second).Truncate(time.Microsecond)
	capacity := signedOverlapWorkload(t, scopes, activeAccounts, from, since, revision, server.URL)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	assetDone := make(chan error, 1)
	var assets bytes.Buffer
	go func() {
		assetDone <- commands.RunAssetCapacityClient(ctx, []string{"tenant", "project"}, server.URL, pitrServiceToken,
			signedOverlapPeerToken, bytes.NewReader(capacity.AssetWorkload), &assets, server.Client().Transport)
	}()
	admission := make(chan signedOverlapAdmission, 1)
	go func() {
		var out bytes.Buffer
		err := commands.RunOperationsClient(ctx, []string{"measure-admission", "tenant", "project"}, server.URL, pitrServiceToken,
			bytes.NewReader(capacity.AdmissionWorkload), &out, server.Client().Transport)
		admission <- signedOverlapAdmission{out.Bytes(), err}
	}()
	var rawLogs bytes.Buffer
	csvPhase.awaitExports(t, ctx)
	close(csvAccepted)
	cmdbPhase.awaitExports(t, ctx)
	publishSignedOverlapScans(t, db, scopes, &rawLogs)
	close(csvPhase.release)
	close(cmdbPhase.release)
	select {
	case err := <-assetDone:
		if err != nil {
			t.Fatalf("同窗资产容量采集失败: %v\n%s", err, assets.Bytes())
		}
	case <-time.After(30 * time.Second):
		t.Fatal("未取得结算后的资产容量报告")
	}
	accepted := awaitManagedSchedule(t, admission)
	if accepted.err != nil {
		t.Fatalf("实际 API 受理采集失败: %v\n%s", accepted.err, accepted.raw)
	}
	capacity.AssetReport, capacity.AdmissionReport = assets.Bytes(), accepted.raw

	ops := signedOverlapOperations(t, db, active, accepted.operationIDs(t, len(active)))
	if receiptArchive != nil {
		capacity.AdmissionArchive = receiptArchive.export(t, db, capacity.From, capacity.Until, len(ops))
		capacity.AdmissionArchiveSource = signedCapacityAdmissionSource
	}
	until := capacityDatabaseTime(t, db).Truncate(time.Microsecond)
	capacity.DispatchLog = overlapControllerArchive(t, rawLogs.Bytes(), revision, "", len(scopes)+1)
	if len(active) < len(scopes) {
		assertSignedOverlapMissingOperationProviders(t, server, capacity, ops[0].Operation, until)
		capacity.RequireOperationProviderCoverage = false
		assertSignedOverlapRelease(t, server, capacity, ops, until, "", "", len(scopes))
		return
	}
	assertSignedOverlapRelease(t, server, capacity, ops, until, "", "", len(scopes))
	if receiptArchive != nil {
		assertSignedCapacityReceiptSubstitutionRejected(t, server, capacity, ops, until)
	}
	if len(scopes) > 1 {
		assertSignedOverlapPeerPressureRejected(t, server, capacity, ops, until)
	}
	omitted := scopes[len(scopes)-1].fixture.provider
	capacity.DispatchLog = overlapControllerArchive(t, rawLogs.Bytes(), revision, omitted, len(scopes)+1)
	if capacity.RequireDispatchProviderCoverage {
		assertSignedOverlapRelease(t, server, capacity, ops, until, "inventory_dispatch_export_provider_coverage_missing", omitted, len(scopes)-1)
		capacity.RequireDispatchProviderCoverage = false
		assertSignedOverlapRelease(t, server, capacity, ops, until, "", "", len(scopes)-1)
	} else {
		assertSignedOverlapRelease(t, server, capacity, ops, until, "inventory_dispatch_export_overlap_unverified", "", 0)
	}
}

func assertSignedOverlapMissingOperationProviders(t *testing.T, server *httptest.Server, capacity capacityReleaseFixture, op operations.Operation, until time.Time) {
	t.Helper()
	capacity.RequireOperationProviderCoverage = true
	args, evidence := operationReleaseFixture(t, server.URL, op.Account, op, capacity.From, until,
		operationReleaseFixtureOptions{Capacity: &capacity})
	selection, _ := signedOverlapCapacitySelection(t, evidence)
	prepare := append([]string{"prepare-release-evidence"}, args[1:7]...)
	const issue = "capacity_operation_provider_coverage_missing"
	var output bytes.Buffer
	err := commands.RunOperationsClient(t.Context(), prepare, server.URL, pitrServiceToken,
		bytes.NewReader(selection), &output, server.Client().Transport)
	if err == nil || !strings.Contains(err.Error(), issue) || output.Len() != 0 {
		t.Fatalf("待签命令应拒绝缺少操作的三云归档: %v", err)
	}
	err = commands.RunOperationsClient(t.Context(), args, server.URL, pitrServiceToken,
		bytes.NewReader(evidence), &output, server.Client().Transport)
	var report struct {
		Passed   bool `json:"passed"`
		Capacity *struct {
			Passed           bool     `json:"passed"`
			MissingProviders []string `json:"missing_operation_providers"`
			Issues           []string `json:"issues"`
		} `json:"capacity"`
	}
	if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil || err == nil || report.Passed || report.Capacity == nil ||
		report.Capacity.Passed || strings.Join(report.Capacity.Issues, ",") != issue ||
		strings.Join(report.Capacity.MissingProviders, ",") != provider.AlibabaECS+","+provider.HuaweiECS {
		t.Fatalf("正式验签应指出缺少操作的两个厂商: %s (%v)", &output, err)
	}
}

type signedOverlapAdmission struct {
	raw []byte
	err error
}

func (a signedOverlapAdmission) operationIDs(t *testing.T, count int) []string {
	t.Helper()
	var report struct {
		Samples []struct {
			OperationIDs []string `json:"operation_ids"`
		} `json:"samples"`
	}
	if err := json.Unmarshal(a.raw, &report); err != nil || len(report.Samples) != 1 || len(report.Samples[0].OperationIDs) != count {
		t.Fatalf("受理报告缺少操作 ID: %v", err)
	}
	return report.Samples[0].OperationIDs
}

func signedOverlapOperations(t *testing.T, db *sql.DB, active []signedOverlapScope, ids []string) []releaseOperationFixture {
	t.Helper()
	store := operations.NewStore(db)
	ops := make([]releaseOperationFixture, 0, len(active))
	for i, scope := range active {
		fixture := scope.fixture
		op, err := store.Get(t.Context(), pitrServiceToken, identity.Scope{Tenant: "tenant", Project: "project"}, ids[i])
		if err != nil || op.Account != fixture.provider || op.Region != fixture.region || op.AssetID != fixture.instance ||
			op.Status != "succeeded" || fixture.writes.Load() != 1 {
			t.Fatalf("%s 的受理账本或单次厂商执行证据不符: %v", fixture.provider, err)
		}
		ops = append(ops, releaseOperationFixture{Provider: fixture.provider, Operation: op})
	}
	return ops
}

func seedSignedOverlapScopes(t *testing.T, db *sql.DB, targets []rolloutPowerTarget) ([]signedOverlapScope, time.Time) {
	t.Helper()
	store := inventory.NewStore(db)
	scopes := make([]signedOverlapScope, 0, len(targets))
	for i, target := range targets {
		fixture := target.fixture()
		if i == 0 {
			seedPowerDrillData(t, db, fixture, target.parked)
		} else {
			remoteIdentity := fixture.account
			if fixture.provider == provider.HuaweiECS {
				remoteIdentity += ":" + fixture.project
			}
			pitrExec(t, db, `INSERT INTO cmp_cloud_accounts(tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
				VALUES ('tenant',$1,'project',$1,'fixture/pitr',$2,'write_enabled')`, fixture.provider, remoteIdentity)
		}
		scanCapacityReleaseInventory(t, store, fixture, target.parked, 1)
		scopes = append(scopes, signedOverlapScope{fixture: fixture, parked: target.parked})
	}
	since := capacityDatabaseTime(t, db).Truncate(time.Microsecond)
	for _, scope := range scopes {
		pitrExec(t, db, `INSERT INTO cmp_inventory_schedules(tenant_id,account_id,region,kind,interval_seconds,next_at)
			VALUES ('tenant',$1,$2,'instance',60,clock_timestamp()+interval '10 minutes')`, scope.fixture.provider, scope.fixture.region)
		scanCapacityReleaseInventory(t, store, scope.fixture, scope.parked, 2)
	}
	return scopes, since
}

func seedSignedOverlapPeer(t *testing.T, db *sql.DB, fixture *powerFixture) {
	t.Helper()
	pitrExec(t, db, `INSERT INTO cmp_tenants VALUES ('export-peer');
		INSERT INTO cmp_projects VALUES ('export-peer','exports');
		INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
		VALUES ('export-peer','reader','service','fixture','reader');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role)
		VALUES ('export-peer','exports','reader','viewer');`)
	hash := sha256.Sum256([]byte(signedOverlapPeerToken))
	pitrExec(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'export-peer','reader',now()+interval '1 hour')`, hash[:])
	pitrExec(t, db, `INSERT INTO cmp_cloud_accounts(tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
		VALUES ('export-peer','peer-account','exports',$1,'fixture/peer','peer-remote','read_only')`, fixture.provider)
	pitrExec(t, db, `WITH scope AS (
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('export-peer','peer-account',$1,'instance',1,now()) RETURNING scope_id
	) INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
	SELECT scope_id,'peer-instance','peer-marker','stopped',1 FROM scope`, fixture.region)
	pitrExec(t, db, `INSERT INTO cmp_inventory_schedules(tenant_id,account_id,region,kind,interval_seconds,next_at)
		VALUES ('export-peer','peer-account',$1,'instance',60,clock_timestamp()+interval '10 minutes')`, fixture.region)
}

type signedOverlapPhase struct {
	status  chan int
	release chan struct{}
}

func newSignedOverlapPhase() *signedOverlapPhase {
	return &signedOverlapPhase{status: make(chan int, 3), release: make(chan struct{})}
}

func (p *signedOverlapPhase) awaitExports(t *testing.T, ctx context.Context) {
	t.Helper()
	deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	success, busy := 0, 0
	for range 3 {
		select {
		case code := <-p.status:
			switch code {
			case http.StatusOK:
				success++
			case http.StatusTooManyRequests:
				busy++
			default:
				t.Fatalf("导出争用返回非预期状态 %d", code)
			}
		case <-deadline.Done():
			t.Fatal("导出未进入预期的双租户争用窗口")
		}
	}
	if success != 2 || busy != 1 {
		t.Fatalf("导出争用应有两个成功和一个 429，实际成功 %d，429 %d", success, busy)
	}
}

type signedOverlapWriter struct {
	http.ResponseWriter
	phase *signedOverlapPhase
	ctx   context.Context
}

func (w *signedOverlapWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *signedOverlapWriter) WriteHeader(code int) {
	w.phase.status <- code
	if code == http.StatusOK {
		select {
		case <-w.ctx.Done():
		case <-w.phase.release:
		}
	}
	w.ResponseWriter.WriteHeader(code)
}

func publishSignedOverlapScans(t *testing.T, db *sql.DB, scopes []signedOverlapScope, logs *bytes.Buffer) {
	t.Helper()
	expected := int64(len(scopes) + 1)
	var scheduled int64
	if err := db.QueryRowContext(t.Context(), `WITH ready AS (
		UPDATE cmp_inventory_schedules SET next_at=statement_timestamp() WHERE fence=0 RETURNING 1
	) SELECT count(*) FROM ready`).Scan(&scheduled); err != nil || scheduled != expected {
		t.Fatalf("主租户与对照租户应有 %d 项计划共同到期，实际 %d: %v", expected, scheduled, err)
	}
	objects := make(map[inventory.Key][]provider.Object, expected)
	for _, scope := range scopes {
		fixture := scope.fixture
		status := "stopped"
		if fixture.running.Load() {
			status = "running"
		}
		key := inventory.Key{Tenant: "tenant", Account: fixture.provider, Region: fixture.region, Kind: provider.Instance}
		objects[key] = []provider.Object{{ID: fixture.instance, Name: "fixture-instance", Status: status},
			{ID: scope.parked, Name: "fixture-instance", Status: "stopped"}}
	}
	peer := inventory.Key{Tenant: "export-peer", Account: "peer-account", Region: scopes[0].fixture.region, Kind: provider.Instance}
	objects[peer] = []provider.Object{{ID: "peer-instance", Name: "peer-marker", Status: "stopped"}}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	scan := inventory.NewStore(db).WithScanObserver(cloud.InventoryScanLogger(logs))
	schedule := controller.NewStore(db).WithDispatchObserver(cloud.InventoryDispatchLogger(logs))
	done := make(chan error, 1)
	go func() {
		done <- schedule.Run(ctx, func(ctx context.Context, task controller.Task) (controller.Publish, error) {
			listed, ok := objects[task.Key]
			if !ok {
				return nil, fmt.Errorf("unplanned inventory scope: %+v", task.Key)
			}
			claim, err := scan.ClaimScheduled(ctx, task.Key, time.Minute, task.CredentialRevision, task.Lease)
			if err != nil {
				return nil, err
			}
			return nil, cloud.ScanInventoryPages(ctx, scan, claim, freshnessDiscovery{objects: listed})
		})
	}()
	pitrWait(t, "same-window inventory publication", func(ctx context.Context) (bool, error) {
		var completed int64
		err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_inventory_schedules
			WHERE fence>0 AND lease_until IS NULL AND last_outcome='success'`).Scan(&completed)
		return completed == expected, err
	})
	stop()
	if err := awaitManagedSchedule(t, done); err != nil {
		t.Fatal(err)
	}
}

func overlapControllerArchive(t *testing.T, raw []byte, revision, omitProvider string, expected int) []byte {
	t.Helper()
	var output bytes.Buffer
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	claims, publications := 0, 0
	for scanner.Scan() {
		var record map[string]json.RawMessage
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			t.Fatal(err)
		}
		switch string(record["msg"]) {
		case `"inventory_dispatch_claimed"`:
			claims++
		case `"inventory_scan_observation"`:
			publications++
			var scan struct {
				Provider string `json:"provider"`
				Tenant   string `json:"tenant"`
			}
			if err := json.Unmarshal(record["scan"], &scan); err != nil || scan.Provider == "" {
				t.Fatalf("盘点发布缺少厂商: %v", err)
			}
			if scan.Tenant == "tenant" && scan.Provider == omitProvider {
				continue
			}
		default:
			t.Fatal("归档收到了非预期的控制器记录")
		}
		record["controller_revision"] = marshalReclaimReleaseJSON(t, revision)
		if err := json.NewEncoder(&output).Encode(record); err != nil {
			t.Fatal(err)
		}
	}
	if err := scanner.Err(); err != nil || claims != expected || publications != expected {
		t.Fatalf("各厂商应各有一次实际领取和发布，实际 %d / %d，均应为 %d: %v", claims, publications, expected, err)
	}
	return output.Bytes()
}

func assertSignedOverlapRelease(t *testing.T, server *httptest.Server, capacity capacityReleaseFixture, ops []releaseOperationFixture,
	until time.Time, issue, missingProvider string, expectedPublications int,
) {
	t.Helper()
	args, evidence, key := operationReleaseFixtureWithReviewKey(t, server.URL, ops[0].Provider, ops[0].Operation, capacity.From, until,
		operationReleaseFixtureOptions{Capacity: &capacity, AdditionalOperations: ops[1:]})
	prepare := append([]string{"prepare-release-evidence"}, args[1:7]...)
	selection, expected := signedOverlapCapacitySelection(t, evidence)
	var draft bytes.Buffer
	err := commands.RunOperationsClient(t.Context(), prepare, server.URL, pitrServiceToken,
		bytes.NewReader(selection), &draft, server.Client().Transport)
	if issue == "" {
		if err != nil || draft.Len() == 0 {
			t.Fatalf("未生成真实待签归档: %v", err)
		}
		evidence = draft.Bytes()
		var prepared struct {
			Capacity map[string]overlapCapacityRef `json:"capacity"`
		}
		if err := json.Unmarshal(evidence, &prepared); err != nil || !maps.Equal(prepared.Capacity, expected) {
			t.Fatalf("待签容量材料的摘要与原件不一致: %v, %v", prepared.Capacity, err)
		}
		assertIncompleteCapacitySelectionRejected(t, server, args, prepare, key, selection)
		if err := os.WriteFile(args[len(args)-1], ed25519.Sign(key, evidence), 0600); err != nil {
			t.Fatal(err)
		}
	} else if err == nil || draft.Len() != 0 || !strings.Contains(err.Error(), "capacity_dispatch_failed") {
		t.Fatalf("缺少发布的归档进入了待签流程: %v", err)
	}
	dispatch := verifyCapacityRelease(t, server, args, evidence, issue)
	assertSignedOverlapPeerClaims(t, dispatch, 1, "")
	if capacity.AdmissionArchiveSource != "" && issue == "" {
		assertSignedCapacityAdmissionArchiveReport(t, server, args, evidence, len(ops), "")
	}
	var details struct {
		Overlap *struct {
			Passed  bool `json:"passed"`
			Exports []struct {
				Publications     int      `json:"publications"`
				MissingProviders []string `json:"missing_providers"`
			} `json:"exports"`
		} `json:"export_overlap"`
	}
	if err := json.Unmarshal(dispatch, &details); err != nil || details.Overlap == nil ||
		details.Overlap.Passed != (issue == "") || len(details.Overlap.Exports) != 4 {
		t.Fatalf("未获得四次成功下载的发布重叠诊断: %s (%v)", dispatch, err)
	}
	for _, export := range details.Overlap.Exports {
		if export.Publications != expectedPublications || strings.Join(export.MissingProviders, ",") != missingProvider {
			t.Fatalf("该导出的发布证据或缺失厂商有误: %+v", export)
		}
	}
}

type overlapCapacityRef struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256,omitempty"`
}

func signedOverlapCapacitySelection(t *testing.T, evidence []byte) ([]byte, map[string]overlapCapacityRef) {
	t.Helper()
	var selection map[string]json.RawMessage
	var expected map[string]overlapCapacityRef
	if err := json.Unmarshal(evidence, &selection); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(selection["capacity"], &expected); err != nil || len(expected) < 5 {
		t.Fatalf("容量夹具缺少负载、受理或控制器材料: %v", err)
	}
	paths := make(map[string]overlapCapacityRef, len(expected))
	for role, ref := range expected {
		paths[role] = overlapCapacityRef{Path: ref.Path}
	}
	selection["capacity"] = marshalReclaimReleaseJSON(t, paths)
	return marshalReclaimReleaseJSON(t, selection), expected
}

func assertIncompleteCapacitySelectionRejected(t *testing.T, server *httptest.Server, args, prepare []string,
	key ed25519.PrivateKey, selection []byte,
) {
	t.Helper()
	var output bytes.Buffer
	if err := os.WriteFile(args[len(args)-1], ed25519.Sign(key, selection), 0600); err != nil {
		t.Fatal(err)
	}
	err := commands.RunOperationsClient(t.Context(), args, server.URL, pitrServiceToken,
		bytes.NewReader(selection), &output, server.Client().Transport)
	if err == nil || output.Len() != 0 || !strings.Contains(err.Error(), "does not match the approved policy") {
		t.Fatalf("有签名但缺少容量摘要的归档应被拒绝: %v", err)
	}
	var incomplete map[string]json.RawMessage
	var refs map[string]overlapCapacityRef
	if err := json.Unmarshal(selection, &incomplete); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(incomplete["capacity"], &refs); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, role string
		ref        overlapCapacityRef
		issue      string
	}{
		{"digest_mismatch", "asset_report", overlapCapacityRef{Path: refs["asset_report"].Path, SHA256: strings.Repeat("0", 64)}, "asset_report_unverified"},
		{"missing_file", "asset_report", overlapCapacityRef{Path: "missing.json"}, "asset_report_unverified"},
		{"duplicate_path", "asset_report", refs["asset_workload"], "does not match the approved policy"},
		{"missing_dispatch", "inventory_dispatch_log", overlapCapacityRef{}, "does not match the approved policy"},
	} {
		t.Run(test.name, func(t *testing.T) {
			files := maps.Clone(refs)
			if test.ref.Path == "" {
				delete(files, test.role)
			} else {
				files[test.role] = test.ref
			}
			incomplete["capacity"] = marshalReclaimReleaseJSON(t, files)
			var output bytes.Buffer
			err := commands.RunOperationsClient(t.Context(), prepare, server.URL, pitrServiceToken,
				bytes.NewReader(marshalReclaimReleaseJSON(t, incomplete)), &output, server.Client().Transport)
			if err == nil || output.Len() != 0 || !strings.Contains(err.Error(), test.issue) {
				t.Fatalf("待签命令应拒绝无效容量材料且不给出归档: %v", err)
			}
		})
	}
}

func signedOverlapWorkload(t *testing.T, scopes []signedOverlapScope, activeAccounts int, from, since time.Time, revision, base string) capacityReleaseFixture {
	t.Helper()
	fixture := scopes[0].fixture
	scope := func(accounts []string, account, project, id, name string, rows int) map[string]any {
		return map[string]any{"expected_csv_rows": rows, "expected_cmdb_rows": rows,
			"allowed_accounts": accounts, "allowed_projects": []string{project},
			"required_asset": map[string]any{"account": account, "region": fixture.region, "kind": "instance", "id": id, "name": name}}
	}
	plan := []map[string]any{}
	for i, format := range []string{"csv", "cmdb"} {
		for _, actor := range []string{"primary", "peer", "peer-contender"} {
			role, offset := actor, i*175
			if actor == "peer-contender" {
				role, offset = "peer", offset+100
			}
			plan = append(plan, map[string]any{"name": fmt.Sprintf("%s-%s", actor, format), "actor": role, "format": format, "offset_ms": offset})
		}
	}
	accounts := make([]string, 0, len(scopes))
	inventoryScopes := make([]inventory.FreshnessScopeKey, 0, len(scopes))
	dispatchCohorts := make([]map[string]any, 0, len(scopes))
	for _, scope := range scopes {
		account := scope.fixture.provider
		accounts = append(accounts, account)
		inventoryScopes = append(inventoryScopes, inventory.FreshnessScopeKey{Provider: account, Account: account, Region: scope.fixture.region, Kind: "instance"})
		dispatchCohorts = append(dispatchCohorts, map[string]any{"tenant": "tenant", "provider": account, "minimum_claims": 1, "maximum_p95_ms": 1000})
	}
	dispatchCohorts = append(dispatchCohorts, map[string]any{"tenant": "export-peer", "provider": fixture.provider, "minimum_claims": 1, "maximum_p95_ms": 1000})
	operationCohorts := make([]commands.OperationLatencyGateCase, 0, activeAccounts)
	batch := operations.BatchInput{Items: make([]operations.BatchItem, 0, activeAccounts)}
	expected := make([]map[string]any, 0, activeAccounts)
	for _, scope := range scopes[:activeAccounts] {
		fixture := scope.fixture
		cohort := latencyGateFixtureCase(fixture.provider, fixture.provider)
		cohort.Region, cohort.MinimumAccepted, cohort.MinimumSuccessBPS = fixture.region, 1, 10000
		cohort.Queue.MaximumP95MS, cohort.Convergence.MaximumP95MS = new(int64(10000)), new(int64(25000))
		operationCohorts = append(operationCohorts, cohort)
		item := operations.Input{Account: fixture.provider, Region: fixture.region, AssetID: fixture.instance, Action: "start"}
		batch.Items = append(batch.Items, operations.BatchItem{Input: item, Revision: 1})
		expected = append(expected, map[string]any{"account": item.Account, "region": item.Region, "action": item.Action, "asset_id": item.AssetID, "resource_kind": provider.Instance})
	}
	assets := commands.AssetCapacityManifest{Tenant: "tenant", Project: "project", APIRevision: revision, Workers: 2, Rate: 5,
		DurationSeconds: 1, MaxP95MS: 1000,
		Cases:      []commands.AssetCapacityQueryCase{{Name: "instances", Kind: provider.Instance, Limit: 10, ExpectedItems: new(2 * len(scopes))}},
		Inventory:  &commands.AssetCapacityInventoryManifest{RepeatSince: &since, IntervalSeconds: 1, Scopes: inventoryScopes},
		Operations: &commands.AssetCapacityOperationsManifest{StartAt: from, SettleSeconds: 22, Cases: operationCohorts},
	}
	assetWorkload := struct {
		commands.AssetCapacityManifest
		Exports map[string]any `json:"export_pressure"`
	}{assets, map[string]any{"peer_tenant": "export-peer", "peer_project": "exports", "cases": plan,
		"primary": scope(accounts, fixture.provider, "project", fixture.instance, "fixture-instance", 2*len(scopes)),
		"peer":    scope([]string{"peer-account"}, "peer-account", "exports", "peer-instance", "peer-marker", 1)}}
	request := map[string]any{"case": "admission", "idempotency_key": "signed-overlap", "expected_operations": expected}
	if activeAccounts == 1 {
		request["command"], request["body"], request["if_match"] = "submit", batch.Items[0].Input, batch.Items[0].Revision
	} else {
		request["command"], request["body"] = "submit-batch", batch
	}
	admission := map[string]any{"api_base": base, "api_revision": revision, "tenant": "tenant", "project": "project", "start_at": from,
		"duration_seconds": 1, "requests_per_second": 1, "workers": 1,
		"cases":    []map[string]any{{"name": "admission", "maximum_p95_ms": 1000}},
		"requests": []map[string]any{request}}
	return capacityReleaseFixture{From: from, Until: from.Add(time.Second),
		AssetWorkload: marshalReclaimReleaseJSON(t, assetWorkload), AdmissionWorkload: marshalReclaimReleaseJSON(t, admission),
		RequireInventoryContinuity: true, RequireWorkloadAPIRevision: true, RequireExportPressure: true,
		WorkerRevision: revision, RequireOperationResourceBinding: true, RequireOperationProviderCoverage: len(scopes) > 1,
		RequireDispatchScopeCoverage: true, RequireDispatchScopeBinding: true, RequireDispatchControllerRevision: true,
		RequireDispatchExportOverlap: true, RequireDispatchProviderCoverage: len(scopes) > 1,
		RequireDispatchPeerClaimOverlap: true, DispatchCohorts: dispatchCohorts,
	}
}
