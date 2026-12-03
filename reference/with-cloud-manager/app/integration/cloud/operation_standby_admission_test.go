package cloudtest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/pgstandby"
)

func TestAcceptanceOperationStandbyAdmission(t *testing.T) {
	if os.Getenv("CLOUD_MANAGER_TEST_FAILOVER") != "1" {
		t.Skip("set CLOUD_MANAGER_TEST_FAILOVER=1 to run the PostgreSQL promotion drill")
	}
	primary, standby, _ := newPITRClusters(t)
	source := primary.start(t)
	cloud := seedPITRPower(t, source)
	const extra = "ins-extra-batch"
	clientAssets := []string{"ins-client-single", "ins-client-batch-one", "ins-client-batch-two"}
	pitrExec(t, source, `INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,fixture.asset,fixture.asset,'stopped',1
		FROM cmp_inventory_scopes CROSS JOIN unnest($1::text[]) AS fixture(asset)`, append([]string{extra}, clientAssets...))
	const replacementVolume = "alternate-witness-disk"
	pitrExec(t, source, `WITH s AS (
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('tenant',$1,$2,'volume',1,now()) RETURNING scope_id
	) INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
	SELECT scope_id,disk,'fixture-volume','available',1 FROM s CROSS JOIN unnest(ARRAY[$3,$4]::text[]) AS disk`,
		cloud.provider, cloud.region, cloud.volumeID(), replacementVolume)
	pitrExec(t, source, `CREATE ROLE admission_reader LOGIN;
		GRANT USAGE ON SCHEMA public TO admission_reader;
		GRANT SELECT ON cmp_instance_operations, cmp_operation_batches, cmp_operation_batch_items, cmp_operation_approval_batches TO admission_reader`)
	sink, err := delivery.NewDestination(delivery.Config{ID: "standby-admission", Tenant: "tenant", Project: "project",
		Endpoint: "https://receiver.invalid/events", Secret: "fixture-standby-receipt-key-with-more-than-32-bytes", IncludeAdmissions: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := delivery.NewStore(source).Register(t.Context(), sink); err != nil {
		t.Fatal(err)
	}
	replica := startCloudFailoverStandby(t, primary, standby, source)
	cfg, err := pgx.ParseConfig(cloudFailoverDSN(t, primary, standby))
	if err != nil {
		t.Fatal(err)
	}
	// 演练使用本地提交，确保保护来自 API 的独立核验。
	cfg.RuntimeParams["synchronous_commit"] = "local"
	writer := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = writer.Close() })
	reader := cfg.Copy()
	reader.User = "admission_reader"
	standbyPool := pgstandby.Open(*reader)
	t.Cleanup(func() { _ = standbyPool.Close() })
	verifier := operations.NewAdmissionStandby(standbyPool)
	api, err := routers.NewAPIWithAdmissionStandby(writer, "", nil, verifier)
	if err != nil {
		t.Fatal(err)
	}
	requireFailoverProbe(t, api, "/readyz", http.StatusOK)
	checkedAPI := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.ServeHTTP(w, r)
		response := w.(*httptest.ResponseRecorder).Result()
		defer func() { _ = response.Body.Close() }()
		header := response.Header.Values(models.OperationReceiptAssuranceHeader)
		if response.StatusCode == http.StatusAccepted {
			if len(header) != 1 || header[0] != models.OperationReceiptStandbyAssurance {
				t.Fatalf("verified receipt is missing evidence: %v", header)
			}
		} else if len(header) != 0 || response.Header.Get("Location") != "" {
			t.Fatalf("unsuccessful receipt included standby evidence %v or an operation location", header)
		}
	})

	batchInput := operations.BatchInput{Items: []operations.BatchItem{
		{Input: operations.Input{Account: cloud.provider, Region: cloud.region, AssetID: pitrParkedInstance, Action: "start"}, Revision: 1},
		{Input: operations.Input{Account: cloud.provider, Region: cloud.region, AssetID: extra, Action: "attach-volume",
			VolumeID: cloud.volumeID(), VolumeRevision: 1}, Revision: 1},
	}}
	const singleKey, batchKey = "witness-single", "witness-batch"
	readBatchReceipt := func(handler http.Handler, status int) operations.BatchReceipt {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, rolloutProject+"/operation-batches/by-idempotency-key", nil)
		req.Header.Set("Authorization", "Bearer "+pitrServiceToken)
		req.Header.Set("Idempotency-Key", batchKey)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != status || res.Header().Get(models.OperationReceiptAssuranceHeader) != "" {
			t.Fatalf("batch lookup has status %d and unexpected assurance: %s", res.Code, res.Body)
		}
		var result struct{ Data operations.BatchReceipt }
		if status == http.StatusOK {
			if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return result.Data
	}
	replicaAPI, err := routers.NewAPI(replica, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	pauseArchiveWitness(t, replica)
	submitFixturePower(t, checkedAPI, cloud.provider, cloud.region, cloud.instance, pitrServiceToken, "start", singleKey, http.StatusServiceUnavailable)
	submitStandbyBatch(t, checkedAPI, batchKey, batchInput, http.StatusServiceUnavailable)
	requireStandbyAdmissionCounts(t, source, 3, 1)
	requireStandbyAdmissionCounts(t, replica, 0, 0)
	committed := readBatchReceipt(api, http.StatusOK)
	if committed.ID == "" || len(committed.Operations) != 2 || committed.Operations[0].AssetID != pitrParkedInstance ||
		committed.Operations[1].AssetID != extra || committed.Operations[1].VolumeID != cloud.volumeID() {
		t.Fatalf("primary failed to recover the committed ordered batch: %+v", committed)
	}
	readBatchReceipt(replicaAPI, http.StatusServiceUnavailable)

	pitrExec(t, replica, "SELECT pg_wal_replay_resume()")
	pitrWait(t, "operation and batch to replay on the standby", func(ctx context.Context) (bool, error) {
		var count int
		err := replica.QueryRowContext(ctx, "SELECT count(*) FROM cmp_instance_operations").Scan(&count)
		return count == 3, err
	})
	one := submitPITRPower(t, checkedAPI, cloud, "start", singleKey)
	batch := submitStandbyBatch(t, checkedAPI, batchKey, batchInput, http.StatusAccepted)
	if !reflect.DeepEqual(committed, batch) {
		t.Fatal("primary lookup and the standby-confirmed replay returned different batches")
	}
	requireStandbyAdmissionCounts(t, replica, 3, 1)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	if err := verifier.Verify(t.Context(), identity.Scope{Tenant: scope.Tenant, Project: "other"}, "", []operations.Operation{one}); err == nil {
		t.Fatal("standby proved a receipt for the wrong project")
	}
	if err := verifier.Verify(t.Context(), scope, batch.ID, []operations.Operation{batch.Operations[1], batch.Operations[0]}); err == nil {
		t.Fatal("standby proved a batch with reordered membership")
	}
	pauseArchiveWitness(t, replica)
	pitrExec(t, writer, `UPDATE cmp_instance_operations SET external_id=$2 WHERE operation_id=$1`, one.ID, clientAssets[0])
	pitrExec(t, writer, `UPDATE cmp_instance_operations SET volume_id=$2 WHERE operation_id=$1`, batch.Operations[1].ID, replacementVolume)
	submitFixturePower(t, checkedAPI, cloud.provider, cloud.region, cloud.instance, pitrServiceToken, "start", singleKey, http.StatusServiceUnavailable)
	submitStandbyBatch(t, checkedAPI, batchKey, batchInput, http.StatusServiceUnavailable)
	pitrExec(t, writer, `UPDATE cmp_instance_operations SET external_id=$2 WHERE operation_id=$1`, one.ID, cloud.instance)
	pitrExec(t, writer, `UPDATE cmp_instance_operations SET volume_id=$2 WHERE operation_id=$1`, batch.Operations[1].ID, cloud.volumeID())
	var restoredLSN string
	if err := source.QueryRowContext(t.Context(), `SELECT pg_current_wal_lsn()::text`).Scan(&restoredLSN); err != nil {
		t.Fatal(err)
	}
	pitrExec(t, replica, `SELECT pg_wal_replay_resume()`)
	pitrWait(t, "restored admission targets to replay", func(ctx context.Context) (bool, error) {
		var restored bool
		err := replica.QueryRowContext(ctx, `SELECT pg_last_wal_replay_lsn()>=$1::pg_lsn`, restoredLSN).Scan(&restored)
		return restored, err
	})
	if replay := submitPITRPower(t, checkedAPI, cloud, "start", singleKey); !reflect.DeepEqual(replay, one) {
		t.Fatal("single receipt changed after the correct asset was restored")
	}
	if replay := submitStandbyBatch(t, checkedAPI, batchKey, batchInput, http.StatusAccepted); !reflect.DeepEqual(replay, batch) {
		t.Fatal("batch receipt changed after the correct volume was restored")
	}
	pitrCommand(t, "pg_ctl", "-D", primary.data, "-m", "immediate", "-w", "stop")
	assertCloudPrimaryStopped(t, primary)
	pitrCommand(t, "pg_ctl", "-D", standby.data, "-w", "-t", "20", "promote")
	if recovered := readBatchReceipt(replicaAPI, http.StatusOK); !reflect.DeepEqual(recovered, batch) {
		t.Fatalf("promoted primary returned a different batch: %+v", recovered)
	}
	requireStandbyAdmissionCounts(t, replica, 3, 1)
	requireFailoverProbe(t, api, "/readyz", http.StatusServiceUnavailable)

	replacement := pitrCluster{data: primary.data + "-replacement", socket: primary.socket}
	replacementDB := startCloudFailoverStandby(t, standby, replacement, replica)
	pitrWait(t, "API to adopt the replacement standby", func(ctx context.Context) (bool, error) {
		w := httptest.NewRecorder()
		api.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/readyz", nil))
		return w.Code == http.StatusOK, nil
	})
	if replay := submitPITRPower(t, checkedAPI, cloud, "start", singleKey); replay.ID != one.ID || !replay.CreatedAt.Equal(one.CreatedAt) {
		t.Fatal("single operation changed across promotion")
	}
	if replay := submitStandbyBatch(t, checkedAPI, batchKey, batchInput, http.StatusAccepted); !reflect.DeepEqual(replay, batch) {
		t.Fatalf("batch receipt changed across promotion: %+v", replay)
	}
	requireStandbyAdmissionCounts(t, replacementDB, 3, 1)
	t.Log("operation admission: 3 protected operations, 1 intact batch, 3 undelivered archive receipts after promotion")

	synchronousWriter := cloudFailoverWriter(t, primary, standby)
	liveAPI, err := routers.NewAPIWithAdmissionStandby(synchronousWriter, "", nil, verifier)
	if err != nil {
		t.Fatal(err)
	}
	requireStandbyAdmissionClientReport(t, liveAPI, replacementDB, cloud, clientAssets)
	requireStandbyAdmissionCounts(t, replacementDB, 6, 2)
	t.Log("TLS admission client recorded standby proof for one single receipt and both members of a new batch")
}

func requireStandbyAdmissionClientReport(t *testing.T, api http.Handler, standby *sql.DB, cloud *powerFixture, assets []string) {
	t.Helper()
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	input := func(asset string) operations.Input {
		return operations.Input{Account: cloud.provider, Region: cloud.region, AssetID: asset, Action: "start"}
	}
	batch := operations.BatchInput{Items: []operations.BatchItem{
		{Input: input(assets[1]), Revision: 1}, {Input: input(assets[2]), Revision: 1},
	}}
	workload, err := json.Marshal(map[string]any{
		"api_base": server.URL, "tenant": "tenant", "project": "project",
		"start_at": time.Now().UTC().Add(time.Second).Truncate(time.Microsecond), "duration_seconds": 2, "requests_per_second": 1, "workers": 2,
		"cases": []map[string]any{{"name": "standby", "maximum_p95_ms": 750}},
		"requests": []map[string]any{
			{"case": "standby", "command": "submit", "idempotency_key": "standby-client-single", "if_match": 1,
				"body": input(assets[0]), "expected_operations": []operations.Input{input(assets[0])}},
			{"case": "standby", "command": "submit-batch", "idempotency_key": "standby-client-batch",
				"body": batch, "expected_operations": []operations.Input{batch.Items[0].Input, batch.Items[1].Input}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	err = commands.RunOperationsClient(t.Context(), []string{"measure-admission", "tenant", "project"},
		server.URL, pitrServiceToken, bytes.NewReader(workload), &output, server.Client().Transport)
	var report struct {
		ThresholdMet bool `json:"threshold_met"`
		Samples      []struct {
			State             string   `json:"state"`
			Status            int      `json:"http_status"`
			BatchID           string   `json:"batch_id"`
			OperationIDs      []string `json:"operation_ids"`
			APIStandbyReceipt bool     `json:"api_standby_receipt"`
		} `json:"samples"`
	}
	if decodeErr := json.Unmarshal(output.Bytes(), &report); err != nil || decodeErr != nil || !report.ThresholdMet || len(report.Samples) != 2 {
		t.Fatalf("standby workload failed: run=%v decode=%v report=%s", err, decodeErr, &output)
	}
	store := operations.NewStore(standby)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	for i, sample := range report.Samples {
		if sample.State != "accepted" || sample.Status != http.StatusAccepted || !sample.APIStandbyReceipt ||
			len(sample.OperationIDs) != i+1 || (sample.BatchID == "") != (i == 0) {
			t.Fatalf("sample %d is missing verified receipt evidence: %+v", i+1, sample)
		}
		for j, id := range sample.OperationIDs {
			var assetID string
			err := standby.QueryRowContext(t.Context(), `SELECT external_id FROM cmp_instance_operations
				WHERE pg_is_in_recovery() AND (tenant_id,project_id,operation_id)=($1,$2,$3)`, scope.Tenant, scope.Project, id).Scan(&assetID)
			if err != nil || assetID != assets[i+j] {
				t.Fatalf("sample %d receipt %d does not match the replacement standby: asset=%q err=%v", i+1, j+1, assetID, err)
			}
		}
	}
	batchSample := report.Samples[1]
	saved, err := store.GetBatch(t.Context(), pitrServiceToken, scope, batchSample.BatchID)
	if err != nil || len(saved.Operations) != len(batchSample.OperationIDs) {
		t.Fatalf("could not read the observed batch from the replacement standby: %v", err)
	}
	for i, operation := range saved.Operations {
		if operation.ID != batchSample.OperationIDs[i] {
			t.Fatalf("batch member %d differs from the observed receipt", i+1)
		}
	}
}

func submitStandbyBatch(t *testing.T, api http.Handler, key string, input operations.BatchInput, status int) operations.BatchReceipt {
	t.Helper()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/tenants/tenant/projects/project/operation-batches", bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+pitrServiceToken)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Idempotency-Key", key)
	w := httptest.NewRecorder()
	api.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("batch returned %d, want %d: %s", w.Code, status, w.Body)
	}
	if status != http.StatusAccepted {
		if w.Header().Get("Location") != "" {
			t.Fatal("unverified batch exposed a receipt")
		}
		return operations.BatchReceipt{}
	}
	var result struct{ Data operations.BatchReceipt }
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Data.ID == "" || len(result.Data.Operations) != len(input.Items) {
		t.Fatalf("invalid batch acceptance: %s: %v", w.Body, err)
	}
	return result.Data
}

func requireStandbyAdmissionCounts(t *testing.T, db *sql.DB, operations, batches int) {
	t.Helper()
	var rows, tasks, outbox, groups int
	err := db.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM cmp_instance_operations),
		(SELECT count(*) FROM cmp_operation_tasks WHERE status='queued'),
		(SELECT count(*) FROM cmp_operation_event_outbox WHERE event_type='operation.admission.accepted' AND delivered_at IS NULL),
		(SELECT count(*) FROM cmp_operation_batches)`).Scan(&rows, &tasks, &outbox, &groups)
	if err != nil || rows != operations || tasks != operations || outbox != operations || groups != batches {
		t.Fatalf("expected consistent admission ledger: rows=%d tasks=%d outbox=%d batches=%d: %v", rows, tasks, outbox, groups, err)
	}
}
