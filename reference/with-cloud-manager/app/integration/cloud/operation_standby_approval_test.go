package cloudtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	operationhttp "with-cloud-manager/app/handlers/operations"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/pgstandby"
)

const standbyReviewKey = "fixture-standby-review"
const standbyReviewToken = "fixture-standby-review-approver-token"

func TestAcceptanceOperationStandbyApprovalBatch(t *testing.T) {
	if os.Getenv("CLOUD_MANAGER_TEST_FAILOVER") != "1" {
		t.Skip("set CLOUD_MANAGER_TEST_FAILOVER=1 to run the PostgreSQL promotion drill")
	}
	primary, standby, _ := newPITRClusters(t)
	source := primary.start(t)
	input := prepareStandbyApprovalBatch(t, source)
	replica := startCloudFailoverStandby(t, primary, standby, source)
	reader := newStandbyApprovalAPI(t, primary, standby)
	api, writer := reader.api, reader.writer
	requireFailoverProbe(t, api, "/readyz", http.StatusServiceUnavailable)
	pitrExec(t, source, `GRANT SELECT ON cmp_operation_approval_batches TO approval_standby_reader`)
	requireFailoverProbe(t, api, "/readyz", http.StatusOK)
	requestStandbyApprovalBatch(t, api, nil, http.StatusNotFound)

	pauseArchiveWitness(t, replica)
	requestStandbyApprovalBatch(t, api, &input, http.StatusServiceUnavailable)
	requestStandbyApprovalBatch(t, api, nil, http.StatusServiceUnavailable)
	assertStandbyApprovalWrites(t, writer, 2, 1)
	assertStandbyApprovalWrites(t, replica, 0, 0)
	resumeApprovalWAL(t, writer, replica)
	committed := requestStandbyApprovalBatch(t, api, &input, http.StatusOK)
	if len(committed.Items) != 2 || committed.Items[0].ID != input.Items[0].ID || committed.Items[1].ID != input.Items[1].ID ||
		committed.Items[0].Status != "queued" || committed.Items[1].Status != "queued" {
		t.Fatalf("unexpected commit: %+v", committed)
	}
	assertSameStandbyApproval(t, api, input, committed)
	checkStandbyApprovalDivergence(t, writer, replica, api, input)

	pitrCommand(t, "pg_ctl", "-D", primary.data, "-m", "immediate", "-w", "stop")
	assertCloudPrimaryStopped(t, primary)
	pitrCommand(t, "pg_ctl", "-D", standby.data, "-w", "-t", "20", "promote")
	requireFailoverProbe(t, api, "/readyz", http.StatusServiceUnavailable)
	requestStandbyApprovalBatch(t, api, nil, http.StatusServiceUnavailable)
	assertSameStandbyApproval(t, pitrAPI(t, replica), input, committed)
	assertStandbyApprovalWrites(t, replica, 2, 1)

	replacement := pitrCluster{data: primary.data + "-replacement", socket: primary.socket}
	replacementDB := startCloudFailoverStandby(t, standby, replacement, replica)
	pitrWait(t, "approval API to adopt the replacement standby", func(ctx context.Context) (bool, error) {
		w := httptest.NewRecorder()
		api.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/readyz", nil))
		return w.Code == http.StatusOK, nil
	})
	assertSameStandbyApproval(t, api, input, committed)
	assertStandbyApprovalWrites(t, replacementDB, 2, 1)
}

func prepareStandbyApprovalBatch(t *testing.T, source *sql.DB) operations.BatchApprovalInput {
	t.Helper()
	cloud := seedPITRPower(t, source)
	pitrExec(t, source, `CREATE ROLE approval_standby_reader LOGIN;
		GRANT USAGE ON SCHEMA public TO approval_standby_reader;
		GRANT SELECT ON cmp_instance_operations, cmp_operation_batches, cmp_operation_batch_items TO approval_standby_reader;
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES ('tenant','reviewer','service','fixture','reviewer');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES ('tenant','project','reviewer','approver');
		INSERT INTO cmp_instance_approval_rules VALUES ('tenant','project','start')`)
	hash := sha256.Sum256([]byte(standbyReviewToken))
	pitrExec(t, source, `INSERT INTO cmp_service_tokens (token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','reviewer',now()+interval '1 hour')`, hash[:])
	api := pitrAPI(t, source)
	first := submitPITRPower(t, api, cloud, "start", "review-first")
	second := submitFixturePower(t, api, cloud.provider, cloud.region, pitrParkedInstance, pitrServiceToken, "start", "review-second", http.StatusAccepted)
	if first.Status != "awaiting_approval" || second.Status != "awaiting_approval" {
		t.Fatalf("fixture did not produce two pending approvals: %s, %s", first.Status, second.Status)
	}
	return operations.BatchApprovalInput{Decision: "approve", Items: []operations.BatchApprovalItem{batchReviewItem(first), batchReviewItem(second)}}
}

type standbyApprovalAPI struct {
	api    http.Handler
	writer *sql.DB
}

func newStandbyApprovalAPI(t *testing.T, primary, standby pitrCluster) standbyApprovalAPI {
	t.Helper()
	cfg, err := pgx.ParseConfig(cloudFailoverDSN(t, primary, standby))
	if err != nil {
		t.Fatal(err)
	}
	cfg.RuntimeParams["synchronous_commit"] = "local"
	writer := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = writer.Close() })
	cfg.User = "approval_standby_reader"
	observer := pgstandby.Open(*cfg)
	t.Cleanup(func() { _ = observer.Close() })
	api, err := routers.NewAPIWithAdmissionStandby(writer, "", nil, operations.NewAdmissionStandby(observer))
	if err != nil {
		t.Fatal(err)
	}
	return standbyApprovalAPI{api: api, writer: writer}
}

func requestStandbyApprovalBatch(t *testing.T, api http.Handler, input *operations.BatchApprovalInput, status int) operations.BatchApprovalReceipt {
	t.Helper()
	path := rolloutProject + "/" + operationhttp.OperationApprovalBatchesPath
	method := http.MethodPost
	var body []byte
	if input == nil {
		path += "/" + operationhttp.AdmissionReceiptPath
		method = http.MethodGet
	} else {
		var err error
		body, err = json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+standbyReviewToken)
	r.Header.Set("Idempotency-Key", standbyReviewKey)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	api.ServeHTTP(w, r)
	requireFreshnessStatus(t, w, status)
	var response struct {
		Data operations.BatchApprovalReceipt
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || (response.Data.ID != "") != (status == http.StatusOK) {
		t.Fatalf("unexpected receipt visibility: %v, %s", err, w.Body)
	}
	return response.Data
}

func assertSameStandbyApproval(t *testing.T, api http.Handler, input operations.BatchApprovalInput, want operations.BatchApprovalReceipt) {
	t.Helper()
	for _, replay := range []*operations.BatchApprovalInput{&input, nil} {
		if got := requestStandbyApprovalBatch(t, api, replay, http.StatusOK); !reflect.DeepEqual(got, want) {
			t.Fatalf("receipt changed: %+v, want %+v", got, want)
		}
	}
}

func checkStandbyApprovalDivergence(t *testing.T, writer, replica *sql.DB, api http.Handler, input operations.BatchApprovalInput) {
	t.Helper()
	pauseArchiveWitness(t, replica)
	var hash, receipt []byte
	if err := writer.QueryRowContext(t.Context(), `SELECT request_hash,receipt FROM cmp_operation_approval_batches WHERE idempotency_key=$1`, standbyReviewKey).Scan(&hash, &receipt); err != nil {
		t.Fatal(err)
	}
	pitrExec(t, writer, `UPDATE cmp_operation_approval_batches SET receipt=jsonb_set(receipt,'{items}',
		jsonb_build_array(receipt->'items'->1,receipt->'items'->0)) WHERE idempotency_key=$1`, standbyReviewKey)
	requestStandbyApprovalBatch(t, api, &input, http.StatusServiceUnavailable)
	requestStandbyApprovalBatch(t, api, nil, http.StatusServiceUnavailable)
	pitrExec(t, writer, `UPDATE cmp_operation_approval_batches SET receipt=$2::jsonb,request_hash=decode(repeat('00',32),'hex')
		WHERE idempotency_key=$1`, standbyReviewKey, string(receipt))
	requestStandbyApprovalBatch(t, api, nil, http.StatusServiceUnavailable)
	pitrExec(t, writer, `UPDATE cmp_operation_approval_batches SET request_hash=$2 WHERE idempotency_key=$1`, standbyReviewKey, hash)
	resumeApprovalWAL(t, writer, replica)
}

func resumeApprovalWAL(t *testing.T, writer, replica *sql.DB) {
	t.Helper()
	var commitLSN string
	if err := writer.QueryRowContext(t.Context(), "SELECT pg_current_wal_insert_lsn()::text").Scan(&commitLSN); err != nil {
		t.Fatal(err)
	}
	pitrExec(t, replica, "SELECT pg_wal_replay_resume()")
	pitrWait(t, "standby to replay the approval receipt", func(ctx context.Context) (bool, error) {
		var replayed bool
		err := replica.QueryRowContext(ctx, "SELECT pg_last_wal_replay_lsn() >= $1::pg_lsn", commitLSN).Scan(&replayed)
		return replayed, err
	})
}

func assertStandbyApprovalWrites(t *testing.T, db *sql.DB, wantItems, wantBatches int) {
	t.Helper()
	var approvals, tasks, batches int
	err := db.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM cmp_instance_operation_approvals),
		(SELECT count(*) FROM cmp_operation_tasks),
		(SELECT count(*) FROM cmp_operation_approval_batches)`).Scan(&approvals, &tasks, &batches)
	if err != nil || approvals != wantItems || tasks != wantItems || batches != wantBatches {
		t.Fatalf("approval rows=%d, tasks=%d, batches=%d, query err=%v", approvals, tasks, batches, err)
	}
}
