package cloudtest

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	billingservice "with-cloud-manager/app/services/billing"
	"with-cloud-manager/internal/billing"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestBillingPullSignedProviderExports(t *testing.T) {
	db := dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO cmp_tenants VALUES ('tenant');
		INSERT INTO cmp_projects VALUES ('tenant','finance'),('tenant','shared')`); err != nil {
		t.Fatal(err)
	}
	pitrExec(t, db, `CREATE SEQUENCE fixture_billing_publication;
		CREATE FUNCTION fixture_bill_publish_conflict() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF nextval('fixture_billing_publication')=1 THEN
				RAISE EXCEPTION 'fixture publication conflict' USING ERRCODE='40001';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER fixture_bill_publish_conflict BEFORE UPDATE ON cmp_billing_pull_jobs
			FOR EACH ROW WHEN (NEW.outcome='published' AND NEW.report_revision=2)
			EXECUTE FUNCTION fixture_bill_publish_conflict();
		CREATE SEQUENCE fixture_billing_cooldown;
		CREATE FUNCTION fixture_bill_cooldown_conflict() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF nextval('fixture_billing_cooldown')=1 THEN
				RAISE EXCEPTION 'fixture cooldown conflict' USING ERRCODE='40001';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER fixture_bill_cooldown_conflict BEFORE INSERT ON cmp_billing_pull_cooldowns
			FOR EACH ROW EXECUTE FUNCTION fixture_bill_cooldown_conflict()`)
	domain, project := strings.Repeat("a", 32), strings.Repeat("b", 32)
	for _, test := range []struct{ vendor, alias, remote, region, bucket, source, format string }{
		{provider.TencentCVM, "tencent", "10001", "ap-guangzhou", "exports-1250000000", billing.Native, "zip"},
		{provider.AlibabaECS, "alibaba", "10002", "cn-hangzhou", "exports-ali", billing.Focus, "csv"},
		{provider.HuaweiECS, "huawei", domain + ":" + project, "cn-north-4", "exports-huawei", billing.Native, "gzip"},
	} {
		t.Run(test.alias, func(t *testing.T) {
			ctx := t.Context()
			if _, err := db.ExecContext(ctx, `INSERT INTO cmp_cloud_accounts
				(tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
				VALUES ('tenant',$1,'finance',$2,$3,'fixture-reference','read_only')`, test.alias, test.vendor, test.remote); err != nil {
				t.Fatal(err)
			}
			manifest := billing.Manifest{Provider: test.vendor, Currency: "CNY",
				Columns: &billing.Columns{Account: "Account", Period: "Month", Billed: "Billed"}}
			header, fields := "Account,Month,Billed\n", test.remote+",2026-11,"
			if test.vendor == provider.HuaweiECS {
				manifest.Columns.Project = "Project"
				header, fields = "Account,Project,Month,Billed\n", domain+","+project+",2026-11,"
			}
			if test.source == billing.Focus {
				manifest.Currency, manifest.Columns, manifest.OffsetMinutes = "", nil, 480
				header = "BillingAccountId,BillingPeriodStart,BillingPeriodEnd,ProviderName,BillingCurrency,BilledCost,EffectiveCost\n"
				fields = "10002,2026-10-31T16:00:00Z,2026-11-30T16:00:00Z,Alibaba Cloud,CNY,"
			}
			makeExport := func(amount string) []byte {
				t.Helper()
				ending := "\n"
				if test.source == billing.Focus {
					ending = ",0.08\n"
				}
				csv := []byte(header + fields + amount + ending)
				return exportFixture(t, test.format, csv)
			}
			var body atomic.Pointer[[]byte]
			baseline := makeExport("0.1")
			next := makeExport("0.2")
			body.Store(&baseline)
			var downloads atomic.Int32
			var heads atomic.Int32
			var watchBudget atomic.Bool
			budgetSamples := make(chan time.Time, 3)
			var mode atomic.Int32
			const object = "2026-11/invoice +subvolume#1"
			const encodedObject = "/2026-11/invoice%20%2Bsubvolume%231"
			key := object + "." + test.format
			host := test.bucket + ".cos." + test.region + ".myqcloud.com"
			switch test.vendor {
			case provider.AlibabaECS:
				host = test.bucket + ".oss-" + test.region + ".aliyuncs.com"
			case provider.HuaweiECS:
				host = test.bucket + ".obs." + test.region + ".myhuaweicloud.com"
			}
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Host != host || r.URL.Path != "/"+key || r.URL.RawQuery != "" || r.URL.EscapedPath() != encodedObject+"."+test.format || r.Header.Get("Accept-Encoding") != "identity" ||
					!validBillingObjectSignature(r, test.vendor, test.region, test.bucket) {
					t.Error("unexpected billing object request or signature")
					w.WriteHeader(400)
					return
				}
				value := *body.Load()
				etag := `"revision-1"`
				if bytes.Equal(value, next) {
					etag = `"revision-2"`
				}
				if r.Method == http.MethodGet {
					downloads.Add(1)
					if r.Header.Get("If-Match") != etag {
						t.Error("unfenced object GET")
						w.WriteHeader(412)
						return
					}
					if mode.Load() == 1 {
						w.WriteHeader(412)
						return
					}
				} else if r.Method != http.MethodHead {
					t.Error("unexpected object method")
					w.WriteHeader(400)
					return
				} else {
					heads.Add(1)
				}
				if watchBudget.Load() {
					var next time.Time
					err := db.QueryRowContext(r.Context(), `SELECT c.next_at FROM cmp_cloud_read_budgets AS c
						JOIN cmp_billing_read_budgets AS b ON b.provider=c.provider AND b.next_at=c.next_at
						WHERE c.provider=$1 AND c.api_class='object-read' AND b.method='*'`, test.vendor).Scan(&next)
					if err != nil {
						t.Errorf("read budget not recorded: %v", err)
					}
					select {
					case budgetSamples <- next:
					default:
						t.Error("unexpected additional object request")
					}
				}
				if mode.Load() == 2 {
					w.Header().Set("Location", "https://unexpected.example.test/bill")
					w.WriteHeader(302)
					return
				}
				if mode.Load() == 3 && r.Method == http.MethodHead && r.Header.Get("If-Match") != "" {
					w.WriteHeader(412)
					return
				}
				if mode.Load() == 5 {
					w.Header().Set("Retry-After", "420")
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				if mode.Load() == 6 && r.Method == http.MethodGet {
					code := "SlowDown"
					if test.vendor == provider.AlibabaECS {
						code = "TotalQpsLimitExceeded"
					}
					w.Header().Set("Content-Type", "application/xml")
					w.Header().Set("Retry-After", "420")
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = fmt.Fprintf(w, `<Error><Code>%s</Code><Message>fixture detail</Message></Error>`, code)
					return
				}
				if mode.Load() == 7 {
					w.Header().Set("Retry-After", "420")
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				w.Header().Set("ETag", etag)
				w.Header().Set("Content-Length", strconv.Itoa(len(value)))
				w.WriteHeader(http.StatusOK)
				if r.Method == http.MethodGet {
					if mode.Load() == 4 {
						value = value[:len(value)-1]
					}
					_, _ = w.Write(value)
				}
			}))
			defer server.Close()
			endpoint, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			transport := cloudFixtureTransport{endpoint: endpoint, transport: server.Client().Transport}
			scope := billing.Key{Tenant: "tenant", Project: "finance", Account: test.alias, Period: "2026-11", Source: test.source}
			profile := billingservice.BillingPullProfile{PullJob: billing.PullJob{Key: scope, Generation: 1, IntervalSeconds: 300,
				Bucket: test.bucket, Region: test.region, Manifest: manifest, Objects: []billing.PullObject{{Key: key, Format: test.format}}},
				Credentials: publiccloud.ObjectCredentials{AccessKeyID: fixtureLaunchKey, AccessKeySecret: fixtureLaunchSecret, SecurityToken: fixtureLaunchSession}}
			if test.format == "zip" {
				profile.Objects[0].Entries = []string{"second.csv", "first.csv"}
			}
			raw, err := json.Marshal([]billingservice.BillingPullProfile{profile})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "billing.json")
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			args := []string{"billing-pull", scope.Tenant, scope.Project, scope.Account, scope.Period, scope.Source}
			var out bytes.Buffer
			pullDB := db
			pull := func(want string, succeed bool) billing.PullStatus {
				t.Helper()
				out.Reset()
				err := billingservice.RunBillingPull(ctx, pullDB, args, path, &out, transport)
				var receipt billing.PullStatus
				if decodeErr := json.Unmarshal(out.Bytes(), &receipt); decodeErr != nil || receipt.Outcome != want || (err == nil) != succeed {
					t.Fatalf("pull outcome: %+v, %v (%v)", receipt, decodeErr, err)
				}
				if strings.Contains(out.String(), fixtureLaunchSecret) || strings.Contains(out.String(), key) {
					t.Fatal("unsafe billing status")
				}
				return receipt
			}
			first := startBillingFixtureController(t, db, path, scope, transport)
			if first.ReportRevision == nil || *first.ReportRevision != 1 || downloads.Load() != 1 {
				t.Fatalf("bad first report: %+v", first)
			}
			claimDB, claimFault := workerDBWithLostCommitReply(t, db)
			claimFault.afterQuery = func(query string) {
				if strings.Contains(query, "WHERE job_id=$1 RETURNING lease_token") {
					claimFault.armed.Store(true)
				}
			}
			beforeClaimHeads := heads.Load()
			pullDB = claimDB
			unchanged := pull("unchanged", true)
			pullDB = db
			if !claimFault.replyLost.Load() || heads.Load() != beforeClaimHeads+1 || downloads.Load() != 1 ||
				unchanged.Observation != first.Observation || unchanged.ReportRevision == nil || *unchanged.ReportRevision != 1 {
				t.Fatalf("unchanged export did not recover its committed claim: %+v HEAD=%d GET=%d",
					unchanged, heads.Load()-beforeClaimHeads, downloads.Load())
			}
			out.Reset()
			source := append([]string{"billing-pull-source"}, args[1:]...)
			source = append(source, first.Observation, "1")
			if err := billingservice.RunBillingPull(ctx, db, source, "", &out, nil); err != nil || !bytes.Equal(out.Bytes(), baseline) {
				t.Fatalf("archive changed original bytes: %v", err)
			}
			out.Reset()
			replay := append([]string{"billing-pull-replay"}, args[1:]...)
			replay = append(replay, first.Observation)
			if err := billingservice.RunBillingPull(ctx, db, replay, "", &out, nil); err != nil || !strings.Contains(out.String(), `"revision":1`) {
				t.Fatalf("compressed source replay: %s %v", out.String(), err)
			}
			settleDB, settleFault := workerDBWithLostCommitReply(t, db)
			var lostSettlements atomic.Int32
			settleFault.onReplyLoss = func() { lostSettlements.Add(1) }
			settleFault.afterQuery = func(query string) {
				if strings.Contains(query, "outcome='deferred'") || strings.Contains(query, "observation=NULLIF($7,'')") {
					settleFault.armed.Store(true)
				}
			}
			body.Store(&next)
			pullDB = settleDB
			verifyBillingReadDeferral(t, db, profile, unchanged, pull, &heads, &downloads)
			pullDB = db
			if lostSettlements.Load() != 2 {
				t.Fatalf("lost deferral replies=%d, want 2", lostSettlements.Load())
			}
			for i, outcome := range []string{"object_changed", "invalid_export", "object_changed", "transport_failed"} {
				mode.Store(int32(i + 1))
				receipt := pull(outcome, false)
				if receipt.ReportRevision == nil || *receipt.ReportRevision != 1 || receipt.Observation != first.Observation ||
					receipt.Failures != i+1 || receipt.NextAt.Before(time.Now().Add(time.Minute)) {
					t.Fatalf("failure changed ledger or ignored retry delay: %+v", receipt)
				}
			}
			mode.Store(0)
			pitrExec(t, db, `INSERT INTO cmp_billing_read_budgets(provider,method,min_interval_ms)
				VALUES ($1,'*',30)`, test.vendor)
			pitrExec(t, db, `INSERT INTO cmp_cloud_read_budgets(provider,remote_identity,api_class,min_interval_ms,next_at)
				VALUES ($1,$2,'object-read',30,clock_timestamp()+interval '1 minute')`, test.vendor, test.remote)
			headCount, downloadCount := heads.Load(), downloads.Load()
			deferred := pull("deferred", false)
			if heads.Load() != headCount || downloads.Load() != downloadCount || deferred.Observation != first.Observation {
				t.Fatal("shared budget deferral sent an object request or changed the current report")
			}
			pitrExec(t, db, "UPDATE cmp_cloud_read_budgets SET next_at='-infinity' WHERE provider=$1", test.vendor)
			pitrExec(t, db, "UPDATE cmp_billing_pull_jobs SET next_at=clock_timestamp() WHERE account_id=$1", scope.Account)
			pitrExec(t, db, "ALTER SEQUENCE fixture_billing_publication RESTART")
			publishDB, fault := workerDBWithLostCommitReply(t, db)
			fault.afterQuery = func(query string) {
				if !strings.Contains(query, "observation=NULLIF($7,'')") {
					return
				}
				var retried bool
				if err := db.QueryRowContext(ctx, `SELECT last_value=2 FROM fixture_billing_publication`).Scan(&retried); err != nil {
					t.Error(err)
				}
				if retried {
					fault.armed.Store(true)
				}
			}
			beforeHeads, beforeDownloads := heads.Load(), downloads.Load()
			watchBudget.Store(true)
			pullDB = publishDB
			second := pull("published", true)
			pullDB = db
			watchBudget.Store(false)
			var attempts int
			if err := db.QueryRowContext(ctx, `SELECT last_value FROM fixture_billing_publication`).Scan(&attempts); err != nil ||
				second.ReportRevision == nil || *second.ReportRevision != 2 || second.Failures != 0 || !fault.replyLost.Load() || attempts != 2 ||
				heads.Load() != beforeHeads+2 || downloads.Load() != beforeDownloads+1 {
				t.Fatalf("new version did not recover from both database faults: status=%+v attempts=%d lost=%t HEAD=%d GET=%d err=%v",
					second, attempts, fault.replyLost.Load(), heads.Load()-beforeHeads, downloads.Load()-beforeDownloads, err)
			}
			if archived, err := billing.NewStore(db).PulledObject(ctx, scope, second.Observation, 1); err != nil || !bytes.Equal(archived, next) {
				t.Fatalf("database recovery changed the published source bytes: %v", err)
			}
			var previous time.Time
			for range 3 {
				select {
				case current := <-budgetSamples:
					if !current.After(previous) {
						t.Fatal("each HEAD and GET must advance the shared read budget")
					}
					previous = current
				default:
					t.Fatal("missing object read budget evidence")
				}
			}
			pitrExec(t, db, "DELETE FROM cmp_billing_read_budgets WHERE provider=$1 AND method='*'", test.vendor)
			pitrExec(t, db, "DELETE FROM cmp_cloud_read_budgets WHERE provider=$1", test.vendor)
			body.Store(&baseline)
			old := pull("historical", true)
			if old.ReportRevision == nil || *old.ReportRevision != 1 {
				t.Fatalf("old export was not recognized: %+v", old)
			}
			ledger := billing.NewStore(db)
			report, err := ledger.Verify(ctx, scope, 2)
			if err != nil || !report.Current || report.Totals[0].Billed == "0.100000000000" {
				t.Fatalf("current report incorrect after replay: %+v %v", report, err)
			}
			otherPeriod := profile
			otherPeriod.Period = "2026-12"
			otherArgs := []string{"billing-pull", scope.Tenant, scope.Project, scope.Account, otherPeriod.Period, scope.Source}
			crossPeriodPath := writeBillingPullProfiles(t, profile, otherPeriod)
			body.Store(&next)
			mode.Store(7)
			beforeUnavailable := time.Now()
			unavailable := pull("transport_failed", false)
			var cooledDown bool
			err = db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cmp_billing_pull_cooldowns
				WHERE (tenant_id,account_id)=($1,$2))`, scope.Tenant, scope.Account).Scan(&cooledDown)
			if err != nil || cooledDown || unavailable.NextAt.Before(beforeUnavailable.Add(419*time.Second)) {
				t.Fatalf("bodyless 503 did not preserve the job-only retry: %+v %v", unavailable, err)
			}
			pitrExec(t, db, "ALTER SEQUENCE fixture_billing_cooldown RESTART")
			pullDB = settleDB
			for _, throttle := range []struct{ mode, gets int32 }{{6, 1}, {5, 0}} {
				mode.Store(throttle.mode)
				beforeThrottle := time.Now()
				priorHeads := heads.Load()
				priorDownloads := downloads.Load()
				throttled := pull("throttled", false)
				if throttled.NextAt.Before(beforeThrottle.Add(419*time.Second)) || heads.Load() != priorHeads+1 || downloads.Load() != priorDownloads+throttle.gets {
					t.Fatalf("throttle recovery changed the retry deadline or object access: %+v HEAD=%d GET=%d",
						throttled, heads.Load()-priorHeads, downloads.Load()-priorDownloads)
				}
				priorHeads = heads.Load()
				out.Reset()
				var cooldown *billing.PullAccountCooldown
				err := billingservice.RunBillingPull(ctx, db, otherArgs, crossPeriodPath, &out, transport)
				if !errors.As(err, &cooldown) || cooldown.RetryAt.Before(throttled.NextAt) || heads.Load() != priorHeads || out.Len() != 0 {
					t.Fatalf("vendor cooldown did not block another period before object access: %v", err)
				}
				pitrExec(t, db, "UPDATE cmp_billing_pull_cooldowns SET retry_at=clock_timestamp() WHERE account_id=$1", scope.Account)
			}
			pullDB = db
			var cooldownAttempts int
			if err := db.QueryRowContext(ctx, `SELECT last_value FROM fixture_billing_cooldown`).Scan(&cooldownAttempts); err != nil ||
				cooldownAttempts != 3 || lostSettlements.Load() != 4 {
				t.Fatalf("cooldown was not settled across both faults: attempts=%d lost settlements=%d err=%v", cooldownAttempts, lostSettlements.Load(), err)
			}
			pitrExec(t, db, `INSERT INTO cmp_billing_read_budgets(provider,method,min_interval_ms,next_at)
				VALUES ($1,'head',60000,clock_timestamp()+interval '1 minute')`, test.vendor)
			beforeHeads, beforeDownloads = heads.Load(), downloads.Load()
			out.Reset()
			err = billingservice.RunBillingPull(ctx, settleDB, otherArgs, crossPeriodPath, &out, transport)
			var firstDeferral billing.PullStatus
			if decodeErr := json.Unmarshal(out.Bytes(), &firstDeferral); decodeErr != nil || err == nil || firstDeferral.Outcome != "deferred" ||
				firstDeferral.AttemptedAt != nil || firstDeferral.ReportRevision != nil || firstDeferral.Observation != "" || firstDeferral.Failures != 0 ||
				lostSettlements.Load() != 5 || heads.Load() != beforeHeads || downloads.Load() != beforeDownloads {
				t.Fatalf("first deferral did not recover its empty ledger state: %+v decode=%v err=%v", firstDeferral, decodeErr, err)
			}
			pitrExec(t, db, "DELETE FROM cmp_billing_read_budgets WHERE provider=$1 AND method='head'", test.vendor)
			evidenceArgs := []string{"billing-pull-evidence", scope.Tenant, scope.Project, scope.Account, scope.Period, scope.Source, first.Observation}
			if !cloudmanager.ValidCommand(evidenceArgs) || cloudmanager.ValidCommand(evidenceArgs[:6]) {
				t.Fatal("archive evidence command has the wrong argument contract")
			}
			out.Reset()
			if err := billingservice.RunBillingPull(ctx, db, evidenceArgs, "", &out, nil); err != nil {
				t.Fatal(err)
			}
			var evidence billing.PullArchiveEvidence
			if err := json.Unmarshal(out.Bytes(), &evidence); err != nil {
				t.Fatal(err)
			}
			expected := billing.PullArchiveObject{Number: 1, Format: test.format, Bytes: len(baseline), SHA256: fmt.Sprintf("%x", sha256.Sum256(baseline))}
			if evidence.Version != 1 || !evidence.ObservationVerified || evidence.ObservationSHA256 != first.Observation || evidence.Tenant != scope.Tenant ||
				evidence.Project != scope.Project || evidence.Report.Provider != test.vendor || evidence.Report.Revision != 1 ||
				evidence.Report.Current || len(evidence.Objects) != 1 || evidence.Objects[0] != expected ||
				strings.Contains(out.String(), fixtureLaunchSecret) || strings.Contains(out.String(), key) {
				t.Fatalf("historical export evidence did not match the original: %+v", evidence)
			}
			scope.Project = "shared"
			if _, err := ledger.PulledObject(ctx, scope, first.Observation, 1); err == nil {
				t.Fatal("archive exposed to a different project")
			}
			out.Reset()
			evidenceArgs[2] = scope.Project
			if err := billingservice.RunBillingPull(ctx, db, evidenceArgs, "", &out, nil); !errors.Is(err, identity.ErrForbidden) || out.Len() != 0 {
				t.Fatalf("another project received archive evidence: %v", err)
			}
			scope.Project = "finance"
			evidenceArgs[2] = scope.Project
			if _, err := db.ExecContext(ctx, "UPDATE cmp_billing_pull_objects SET raw=decode('00','hex') WHERE observation=$1", first.Observation); err != nil {
				t.Fatal(err)
			}
			if _, err := ledger.VerifyPulledExport(ctx, scope, first.Observation); !errors.Is(err, billing.ErrCorrupt) {
				t.Fatalf("damaged vendor archive passed replay: %v", err)
			}
			out.Reset()
			if err := billingservice.RunBillingPull(ctx, db, evidenceArgs, "", &out, nil); !errors.Is(err, billing.ErrCorrupt) || out.Len() != 0 {
				t.Fatalf("damaged vendor archive emitted evidence: %v", err)
			}
			claimFault.replyLost.Store(false)
			claimFault.onReplyLoss = func() {
				pitrExec(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1
					WHERE (tenant_id,project_id,account_id)=($1,$2,$3)`, scope.Tenant, scope.Project, scope.Account)
			}
			beforeHeads, beforeDownloads = heads.Load(), downloads.Load()
			out.Reset()
			err = billingservice.RunBillingPull(ctx, claimDB, args, path, &out, transport)
			if err == nil || err.Error() != "billing storage unavailable" || out.Len() != 0 || !claimFault.replyLost.Load() ||
				heads.Load() != beforeHeads || downloads.Load() != beforeDownloads {
				t.Fatalf("claim with rotated credentials reached object storage: err=%v lost=%t HEAD=%d GET=%d",
					err, claimFault.replyLost.Load(), heads.Load()-beforeHeads, downloads.Load()-beforeDownloads)
			}
		})
	}
}

func verifyBillingReadDeferral(t *testing.T, db *sql.DB, profile billingservice.BillingPullProfile, prior billing.PullStatus,
	pull func(string, bool) billing.PullStatus, heads, downloads *atomic.Int32,
) {
	t.Helper()
	beforeHeads, beforeDownloads := heads.Load(), downloads.Load()
	pitrExec(t, db, `INSERT INTO cmp_billing_read_budgets(provider,tenant_id,account_id,region,source,method,min_interval_ms,next_at)
		SELECT $1,$2,$3,$4,$5,method,60000,clock_timestamp()+interval '5 minutes'
		FROM unnest(ARRAY['head','get']) AS method`,
		profile.Manifest.Provider, profile.Tenant, profile.Account, profile.Region, profile.Source)
	for i, method := range []string{"head", "get"} {
		got := pull("deferred", false)
		if got.ReportRevision == nil || prior.ReportRevision == nil || *got.ReportRevision != *prior.ReportRevision ||
			got.Observation != prior.Observation || got.Failures != prior.Failures || got.AttemptedAt == nil || prior.AttemptedAt == nil ||
			!got.AttemptedAt.Equal(*prior.AttemptedAt) || !got.NextAt.After(time.Now().Add(4*time.Minute)) {
			t.Fatalf("%s deferral changed the published report or failure state: %+v", method, got)
		}
		if heads.Load() != beforeHeads+int32(i) || downloads.Load() != beforeDownloads {
			t.Fatalf("unbudgeted object request during %s deferral: HEAD=%d GET=%d", method, heads.Load(), downloads.Load())
		}
		pitrExec(t, db, "DELETE FROM cmp_billing_read_budgets WHERE provider=$1 AND method=$2", profile.Manifest.Provider, method)
	}
}

func startBillingFixtureController(t *testing.T, db *sql.DB, path string, scope billing.Key, transport http.RoundTripper) billing.PullStatus {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan error, 1)
	go func() {
		done <- billingservice.RunBillingPull(ctx, db, []string{"billing-pull-controller"}, path, io.Discard, transport)
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	store := billing.NewStore(db)
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		status, err := store.PullStatus(ctx, scope)
		if err == nil && status.Outcome == "published" {
			return status
		}
		select {
		case <-ctx.Done():
			t.Fatalf("controller did not publish: %+v %v", status, err)
		case <-ticker.C:
		}
	}
}

func validBillingObjectSignature(r *http.Request, vendor, region, bucket string) bool {
	switch vendor {
	case provider.TencentCVM:
		return validFixtureCOSSignature(r, "")
	case provider.AlibabaECS:
		return validFixtureOSSSignature(r, region, "/"+bucket+r.URL.EscapedPath())
	case provider.HuaweiECS:
		date := r.Header.Get("Date")
		stamp, err := http.ParseTime(date)
		if err != nil || time.Since(stamp).Abs() > time.Minute || r.Header.Get("X-Obs-Security-Token") != fixtureLaunchSession {
			return false
		}
		signed := fmt.Sprintf("%s\n\n\n%s\nx-obs-security-token:%s\n/%s%s", r.Method, date, fixtureLaunchSession, bucket, r.URL.EscapedPath())
		signature := base64.StdEncoding.EncodeToString(fixtureBucketMAC(sha1.New, []byte(fixtureLaunchSecret), signed))
		return hmac.Equal([]byte("OBS "+fixtureLaunchKey+":"+signature), []byte(r.Header.Get("Authorization")))
	}
	return false
}

func exportFixture(t *testing.T, format string, csv []byte) []byte {
	t.Helper()
	var raw bytes.Buffer
	switch format {
	case "zip":
		archive := zip.NewWriter(&raw)
		for i, name := range []string{"first.csv", "second.csv", "readme.txt"} {
			file, err := archive.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			content := csv
			if i == 1 {
				content = bytes.Replace(csv, []byte(",0.1\n"), []byte(",0.05\n"), 1)
				content = bytes.Replace(content, []byte(",0.2\n"), []byte(",0.10\n"), 1)
			}
			if _, err := file.Write(content); err != nil {
				t.Fatal(err)
			}
		}
		if err := archive.Close(); err != nil {
			t.Fatal(err)
		}
	case "gzip":
		archive := gzip.NewWriter(&raw)
		if _, err := archive.Write(csv); err != nil {
			t.Fatal(err)
		}
		if err := archive.Close(); err != nil {
			t.Fatal(err)
		}
	default:
		return csv
	}
	return raw.Bytes()
}
