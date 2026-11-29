package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	billingservice "with-cloud-manager/app/services/billing"
	"with-cloud-manager/internal/billing"
)

func checkPulledProjectClose(t *testing.T, db *sql.DB, key billing.Key, observation string, marker, original []byte) {
	t.Helper()
	ctx := t.Context()
	evidence, err := billing.NewStore(db).VerifyPulledExportEvidence(ctx, key, observation)
	if err != nil {
		t.Fatal(err)
	}
	approval := projectCloseApproval(evidence.Report)
	proof := billing.ClosePullEvidence{ObservationSHA256: observation, CompletionSHA256: fmt.Sprintf("%x", sha256.Sum256(marker)),
		ArchiveSHA256: evidence.ArchiveSHA256}
	approval.PullEvidence = &proof
	manifest := billing.ProjectCloseManifest{Version: 1, Tenant: key.Tenant, Project: key.Project,
		Period: key.Period, Source: key.Source, Accounts: []billing.ProjectCloseAccount{approval}}
	cli := runProjectClose(t, db, manifest, "", "")
	if len(cli.Accounts) != 1 || cli.Accounts[0].Report == nil || cli.Accounts[0].Report.VerifiedPullEvidence == nil ||
		*cli.Accounts[0].Report.VerifiedPullEvidence != proof {
		t.Fatalf("CLI evidence did not identify the approved pull: %+v", cli)
	}

	execBillingSummary(t, db, `INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
		VALUES ('tenant','admin','service','test','admin');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES ('tenant','finance','admin','admin')`)
	hash := sha256.Sum256([]byte(summaryAdmin))
	execBillingSummary(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','admin',statement_timestamp()+interval '1 hour')`, hash[:])
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	post := func(body []byte, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, projectClosePath, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+summaryAdmin)
		return assertCloseResponse(t, api, req, status)
	}
	body, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	verifyOnline := func(body []byte, expected billing.ClosePullEvidence) {
		t.Helper()
		var result billingservice.ProjectCloseEvidence
		testsupport.DecodeProjectData(t, post(body, http.StatusOK), &result)
		if !result.Passed || len(result.Accounts) != 1 || result.Accounts[0].Report == nil ||
			result.Accounts[0].Report.VerifiedPullEvidence == nil || *result.Accounts[0].Report.VerifiedPullEvidence != expected {
			t.Fatalf("online evidence did not identify the approved pull: %+v", result)
		}
	}
	verifyOnline(body, proof)
	duplicate := bytes.Replace(body, []byte(`"pull_evidence":{`), []byte(`"PULL_EVIDENCE":null,"pull_evidence":{`), 1)
	post(duplicate, http.StatusBadRequest)
	archiveOnly := proof
	archiveOnly.CompletionSHA256 = ""
	manifest.Accounts[0].PullEvidence = &archiveOnly
	archiveBody, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	verifyOnline(archiveBody, archiveOnly)
	runProjectClose(t, db, manifest, "", "")

	wrongArchive := proof
	wrongArchive.ArchiveSHA256 = strings.Repeat("f", 64)
	manifest.Accounts[0].PullEvidence = &wrongArchive
	runProjectClose(t, db, manifest, key.Account, "archive_unverified")

	manifest.Accounts[0].PullEvidence = &billing.ClosePullEvidence{ObservationSHA256: observation,
		CompletionSHA256: strings.Repeat("f", 64)}
	runProjectClose(t, db, manifest, key.Account, "archive_unverified")

	execBillingSummary(t, db, `UPDATE cmp_billing_pull_objects SET raw=convert_to(repeat('x',16*1024*1024),'UTF8')
		WHERE observation=$1`, observation)
	post(body, http.StatusUnprocessableEntity)
	execBillingSummary(t, db, "UPDATE cmp_billing_pull_objects SET raw=$2 WHERE observation=$1", observation, original)
	verifyOnline(body, proof)
}
