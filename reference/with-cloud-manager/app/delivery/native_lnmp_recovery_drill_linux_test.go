//go:build linux

package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const nativeDrillFileSample = "protected website release\n"

func TestLiveNativeLNMPRecoveryDrill(t *testing.T) {
	const operationID = "00000000-0000-4000-8000-000000000173"
	if os.Getenv("CMP_TEST_NATIVE_RECOVERY_DRILL") != "1" {
		t.Skip("requires an isolated Linux MySQL 8 installation and an unprivileged account")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	profile, point := prepareNativeDrill(t, ctx, t.TempDir(), false)
	profile.ConsoleRecovery = os.Getenv("CMP_TEST_NATIVE_RECOVERY_DRILL_CONSOLE") == "1"
	if profile.ConsoleRecovery {
		profile.ProtectUntil = time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	}
	profilePath := filepath.Join(filepath.Dir(profile.Destination), "profile.json")
	writeNativeDrillFixture(t, profilePath, profile)

	staged, err := VerifySiteRecoveryPoint(ctx, profile.Repository, point.Point.ID, point.SHA256)
	if err != nil || staged.SHA256 != point.SHA256 {
		t.Fatalf("source backup evidence: %+v %v", staged, err)
	}
	approved, err := PlanSiteRecoveryDrill(ctx, profilePath)
	if err != nil || approved.Summary.Mode != NativeRecoveryDrillMode ||
		profile.ConsoleRecovery != (approved.Summary.CatalogGeneration != "") {
		t.Fatalf("create native drill plan: %+v %v", approved, err)
	}

	guarded := profile
	guarded.NativeMySQL = nil
	writeNativeDrillFixture(t, profilePath, guarded)
	if _, err := PlanSiteRecoveryDrill(ctx, profilePath); err == nil {
		t.Fatal("ambiguous engine accepted with native point")
	}
	writeNativeDrillFixture(t, profilePath, profile)
	denied := errors.New("approval denied by fixture")
	if _, wrote, err := ExecuteSiteRecoveryDrill(ctx, profilePath, operationID, approved, true, func(context.Context) error {
		return denied
	}); wrote || !errors.Is(err, denied) {
		t.Fatalf("denied durable write: %t %v", wrote, err)
	}
	if _, wrote, err := ExecuteSiteRecoveryDrill(ctx, profilePath, operationID, approved, false, nil); wrote || err == nil {
		t.Fatalf("unexecuted operation had a recovery result: %t %v", wrote, err)
	}
	// 模拟执行器完成导入后撤销授权。目标目录必须仍为空缺。
	gates := 0
	if _, wrote, err := ExecuteSiteRecoveryDrill(ctx, profilePath, "blocked-publish", approved, true, func(context.Context) error {
		gates++
		if gates == 3 {
			return denied
		}
		return nil
	}); !wrote || gates != 3 || !errors.Is(err, denied) {
		t.Fatalf("expected authorization fence at publication: wrote=%t gates=%d %v", wrote, gates, err)
	}
	if _, err := os.Lstat(profile.Destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("authorization loss published a result: %v", err)
	}
	// 保持网页样本不变，仅在导入前改写同长度的非样本文件。
	gates = 0
	_, changed, driftErr := ExecuteSiteRecoveryDrill(ctx, profilePath, "changed-website", approved, true, func(context.Context) error {
		gates++
		if gates != 2 {
			return nil
		}
		files, err := filepath.Glob(filepath.Join(filepath.Dir(profile.Destination), ".ndr-*", "result", "website", "assets.css"))
		if err != nil || len(files) != 1 {
			t.Fatalf("网站暂存文件数量异常 %v %v", files, err)
		}
		return os.WriteFile(files[0], []byte("body { color: white; }\n"), 0600)
	})
	var phase *OperationPhaseError
	if !changed || gates != 2 || !errors.As(driftErr, &phase) || phase.Phase != "website" || !errors.Is(driftErr, errRecoveryDrill) {
		t.Fatalf("未拦截网站内容漂移 %d %v", gates, driftErr)
	}
	if _, err := os.Lstat(profile.Destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("错误发布目录 %v", err)
	}
	gates = 0
	report, wrote, err := ExecuteSiteRecoveryDrill(ctx, profilePath, operationID, approved, true, func(context.Context) error {
		gates++
		return nil
	})
	if err != nil || !wrote || gates != 3 || !report.ValidMeasurements() || !report.ObjectivesMet ||
		report.Format != siteRecoveryTreeFormat || report.TreeSHA256 == "" || report.DatabaseSHA256 == "" || report.RowSampleSHA256 != profile.DatabaseSample.SHA256 {
		t.Fatalf("isolated MySQL and file restore: %+v wrote=%t gates=%d %v", report, wrote, gates, err)
	}
	dir := profile.Destination
	for _, name := range []string{"website/index.html", "website/assets.css", "configuration.json", "data/fixture/proof.ibd", "recovery-report.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "database.sql")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("raw database dump remained after replay: %v", err)
	}
	config, err := os.ReadFile(filepath.Join(dir, "my.cnf"))
	if err != nil || !strings.Contains(string(config), "datadir="+dir+"/data") || !strings.Contains(string(config), "skip-networking") {
		t.Fatalf("published options did not target the isolated destination: %v", err)
	}
	verify := func() SiteRecoveryDrillReport {
		t.Helper()
		observed, ran, err := ExecuteSiteRecoveryDrill(ctx, profilePath, operationID, approved, false, nil)
		if ran || err != nil || observed != report {
			t.Fatalf("receipt readback: %+v replayed=%t %v", observed, ran, err)
		}
		return observed
	}
	verify()
	reportFile := filepath.Join(dir, recoveryDrillReportFile)
	altered := report
	altered.TreeSHA256 = sum([]byte("modified"))
	writeNativeDrillFixture(t, reportFile, altered)
	if _, err := VerifySiteRecoveryDrill(ctx, profilePath, operationID, approved.SHA256); err == nil {
		t.Fatal("未拦截错误网站摘要")
	}
	legacy := report
	legacy.Format, legacy.TreeSHA256 = 1, ""
	writeNativeDrillFixture(t, reportFile, legacy)
	if old, ran, err := ExecuteSiteRecoveryDrill(ctx, profilePath, operationID, approved, false, nil); err != nil || ran || old != legacy {
		t.Fatalf("旧报告核对失败 %v", err)
	}
	writeNativeDrillFixture(t, reportFile, report)
	verify()
	if output := os.Getenv("CMP_TEST_NATIVE_RECOVERY_DRILL_PROOF"); output != "" {
		writeNativeDrillFixture(t, output, struct {
			Plan   SiteRecoveryDrillPlan   `json:"plan"`
			Report SiteRecoveryDrillReport `json:"report"`
		}{approved, report})
	}
	if _, err := VerifySiteRecoveryDrill(ctx, profilePath, "unrelated-drill", approved.SHA256); err == nil {
		t.Fatal("another operation recovered the first operation's receipt")
	}
	for _, name := range []string{"website/assets.css", "data/fixture/proof.ibd"} {
		file := filepath.Join(dir, name)
		original, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, append(append([]byte(nil), original...), 'x'), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifySiteRecoveryDrill(ctx, profilePath, operationID, approved.SHA256); err == nil {
			t.Fatalf("changed material accepted: %s", name)
		}
		if err := os.WriteFile(file, original, 0600); err != nil {
			t.Fatal(err)
		}
		verify()
	}
	verifyIsolatedMySQLPITRReplay(t, ctx, profile)
	if profile.ConsoleRecovery {
		if _, err := RetireSiteRecoveryPoint(ctx, profile.Repository, profile.PointID, profile.PointSHA256); !errors.Is(err, ErrRecoveryPointHeld) {
			t.Fatalf("recovery did not protect its source until the approved deadline: %v", err)
		}
		profile.ConsoleRecovery = false
		writeNativeDrillFixture(t, profilePath, profile)
		verify()
		// 只在测试仓库模拟时间到期，再按正常路径归档恢复点。
		holdPath := filepath.Join(profile.Repository, recoveryPointDirectory, recoveryPointHoldPrefix+profile.PointID+".json")
		writeNativeDrillFixture(t, holdPath, recoveryPointHold{
			RecoverySHA256: profile.PointSHA256, ProtectUntil: time.Now().UTC().Truncate(time.Second).Add(-time.Hour),
		})
		if _, err := RetireSiteRecoveryPoint(ctx, profile.Repository, profile.PointID, profile.PointSHA256); err != nil {
			t.Fatal(err)
		}
		for _, artifact := range point.Point.artifacts() {
			if err := os.RemoveAll(filepath.Join(profile.Repository, artifact.Manifest.ID)); err != nil {
				t.Fatal(err)
			}
		}
		verify()
		if _, err := VerifySiteRecoveryDrill(ctx, profilePath, operationID, approved.SHA256); err != nil {
			t.Fatalf("read back the published result after source retention: %v", err)
		}
		if _, err := PlanSiteRecoveryDrill(ctx, profilePath); err == nil {
			t.Fatal("a retired point was accepted as a new recovery source")
		}
	}
	t.Logf("MySQL source dump restored; all published files and database sealed; RPO=%dms RTO=%dms", report.ObservedRPOMS, report.ObservedRTOMS)
}

func verifyIsolatedMySQLPITRReplay(t *testing.T, ctx context.Context, profile SiteRecoveryDrillProfile) {
	t.Helper()
	dir := t.TempDir()
	before, after := int64(1), int64(2)
	p := MySQLPITRApprovalProfile{MySQLD: profile.NativeMySQL.Server.Path, MySQL: profile.NativeMySQL.Client.Path, Database: "pitr_fixture",
		Witness: PITRWitness{Table: "marker", KeyColumn: "id", Column: "value", BeforeKey: &before, AfterKey: &after, SHA256: sum([]byte("before"))}}
	readBack, err := p.replayMySQL(ctx, dir, strings.NewReader("CREATE TABLE marker(id INT PRIMARY KEY, value VARCHAR(32)); INSERT INTO marker VALUES (1,'before');"))
	if err != nil || readBack.IsZero() {
		t.Fatalf("existing MySQL PITR replay and witness: %v", err)
	}
}

// 仅为隔离的 API 验收进程生成联合恢复点，目标留给获批的连接器创建。
func TestPrepareNativeRecoveryPoint(t *testing.T) {
	base := os.Getenv("CMP_TEST_NATIVE_POINT_DIR")
	if base == "" {
		t.Skip("requires a disposable native recovery workspace")
	}
	if os.Geteuid() == 0 || !filepath.IsAbs(base) || filepath.Clean(base) != base {
		t.Fatal("use an absolute private path as an unprivileged account")
	}
	if err := os.Mkdir(base, 0700); err != nil {
		t.Fatal(err)
	}
	profile, _ := prepareNativeDrill(t, t.Context(), base, false)
	profile.ConsoleRecovery = true
	profile.ProtectUntil = time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	writeNativeDrillFixture(t, filepath.Join(base, "profile.json"), profile)
}

func prepareNativeDrill(t *testing.T, ctx context.Context, base string, web bool) (SiteRecoveryDrillProfile, SiteRecoveryReceipt) {
	t.Helper()
	if err := os.Chmod(base, 0700); err != nil {
		t.Fatal(err)
	}
	server, client := NativeLNMPBinary{Path: "/usr/sbin/mysqld"}, NativeLNMPBinary{Path: "/usr/bin/mysql"}
	var err error
	for _, binary := range []*NativeLNMPBinary{&server, &client} {
		binary.SHA256, err = pitrExecutable(ctx, binary.Path)
		if err != nil {
			t.Fatal(err)
		}
	}
	content, repository, source := filepath.Join(base, "source"), filepath.Join(base, "repo"), filepath.Join(base, "mysql-src")
	for _, path := range []string{content, repository, source} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	webFiles := map[string]string{"index.html": nativeDrillFileSample, "assets.css": "body { color: black; }\n"}
	if web {
		webFiles["readyz.php"] = restoredPHPProbe
	}
	for name, contents := range webFiles {
		if err := os.WriteFile(filepath.Join(content, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	site := NativeLNMPProfile{Name: "protected-site", Version: "v1", Database: "fixture",
		WebPort: 18088, Content: content, Config: filepath.Join(base, "original-config"),
		MySQLData: filepath.Join(source, "data"), Password: filepath.Join(base, "credential"), MySQL: server}
	files := map[string]string{"nginx.conf": "source nginx configuration\n"}
	raw, err := json.Marshal(NativeLNMPReceipt{Name: site.Name, Version: site.Version, HealthURL: nativeLNMPHealthURL(site.WebPort),
		Files: map[string]string{"nginx.conf": sum([]byte(files["nginx.conf"]))}})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(nativeLNMPRecoveryConfiguration{Profile: site, Receipt: string(raw), Files: files})
	if err != nil {
		t.Fatal(err)
	}
	host, err := ServiceHostIdentity()
	if err != nil {
		t.Fatal(err)
	}
	repo, err := openRecoveryRepository(ctx, repository)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := repo.closeChecked(); err != nil {
			t.Error(err)
		}
	}()
	tree, err := os.OpenRoot(content)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := tree.Close(); err != nil {
			t.Error(err)
		}
	}()
	point := SiteRecoveryPoint{Version: 2, ID: "joint", WindowStart: time.Now().UTC(), SourcePort: site.WebPort,
		NativeLNMP: &NativeLNMPRecoverySource{Name: site.Name, Version: site.Version, HostSHA256: host,
			ReleaseSHA256: sum(raw), MySQLSHA256: server.SHA256}}
	capture := func(meta SnapshotManifest, artifact func(io.Writer) error) RecoveryArtifact {
		t.Helper()
		meta.Source = site.Name
		value, err := repo.captureRecoveryArtifact(ctx, meta, artifact)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	point.NativeLNMP.Configuration = capture(SnapshotManifest{ID: "cfg", Engine: nativeLNMPConfigEngine, EngineID: host},
		func(w io.Writer) error { _, err := w.Write(body); return err })
	point.Files = capture(SnapshotManifest{ID: "site-files", Engine: "website-files"},
		func(w io.Writer) error { return backupSnapshotTree(ctx, tree, w, validSitePath, "") })
	point.Database = nativeDrillDump(t, ctx, repo, source, site, isolatedMySQL{server: server.Path, client: client.Path})
	point.WindowEnd = time.Now().UTC()
	receipt, err := repo.recordRecoveryPoint(ctx, point)
	if err != nil {
		t.Fatal(err)
	}
	key, maxRPO := int64(7), int64(120_000)
	profile := SiteRecoveryDrillProfile{Name: site.Name, Version: site.Version, Repository: repository,
		PointID: point.ID, PointSHA256: receipt.SHA256, Destination: filepath.Join(base, "isolated-result"),
		FailureAt: time.Now().UTC(), MaxRPOMillis: &maxRPO, MaxRTOMillis: 120_000,
		FileSample: "index.html", FileSHA256: sum([]byte(nativeDrillFileSample)),
		DatabaseSample: SiteRowProbe{Table: "proof", KeyColumn: "id", Key: &key, Column: "payload", SHA256: sum([]byte{0, 17, 255})},
		NativeMySQL:    &NativeRecoveryMySQL{Server: server, Client: client}}
	return profile, receipt
}

func nativeDrillDump(t *testing.T, ctx context.Context, repo *snapshotRepository, source string, site NativeLNMPProfile, mysql isolatedMySQL) RecoveryArtifact {
	t.Helper()
	var artifact RecoveryArtifact
	_, err := mysql.run(ctx, source, func() (time.Time, error) {
		const setup = "CREATE DATABASE fixture; USE fixture; CREATE TABLE proof(id int PRIMARY KEY, payload VARBINARY(16));" +
			"INSERT INTO proof VALUES(7,0x0011FF); CREATE VIEW proof_view AS SELECT id FROM proof; " +
			"CREATE PROCEDURE proof_count() SELECT COUNT(*) FROM proof; " +
			"CREATE EVENT proof_event ON SCHEDULE EVERY 1 HOUR DO SELECT COUNT(*) FROM proof;"
		if _, err := mysql.admin(ctx, source, setup); err != nil {
			return time.Time{}, err
		}
		uuid, err := mysql.admin(ctx, source, "SELECT @@GLOBAL.server_uuid")
		if err != nil {
			return time.Time{}, err
		}
		artifact, err = repo.captureRecoveryArtifact(ctx, SnapshotManifest{ID: "database", Source: site.Name,
			Engine: nativeLNMPMySQLEngine, EngineID: uuid, Database: site.Database}, func(out io.Writer) error {
			cmd := exec.CommandContext(ctx, "/usr/bin/mysqldump", "--no-defaults", "--protocol=SOCKET",
				"--socket="+filepath.Join(source, "socket", "mysql.sock"), "--user=root", "--skip-password",
				"--single-transaction", "--quick", "--no-tablespaces", "--set-gtid-purged=OFF", "--skip-add-drop-table",
				"--hex-blob", "--routines", "--events", "--triggers", site.Database)
			cmd.Stdout = out
			return cmd.Run()
		})
		return time.Now().UTC(), err
	})
	if err != nil {
		t.Fatal(err)
	}
	return artifact
}

func writeNativeDrillFixture(t *testing.T, path string, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}
