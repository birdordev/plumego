package cloudtest

import (
	"bytes"
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/handlers/accounts"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
)

const redfishDeliveryFixtureRevision = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func captureRedfishDeliveryHardware(t *testing.T, db *sql.DB, profile string) cloud.RedfishHardwareEvidence {
	t.Helper()
	var raw bytes.Buffer
	if err := cloud.RunRedfishHardwareEvidence(t.Context(), inventory.NewStore(db), []string{"lab", "compute", "bmc", "lab", powerSystem},
		freshnessToken, profile, &raw); err != nil {
		t.Fatal(err)
	}
	var hardware cloud.RedfishHardwareEvidence
	if err := json.Unmarshal(raw.Bytes(), &hardware); err != nil {
		t.Fatal(err)
	}
	hardware.BuildRevision = redfishDeliveryFixtureRevision
	return hardware
}

func prepareRedfishEventOnlyRelease(t *testing.T, app http.Handler, from time.Time, hardware cloud.RedfishHardwareEvidence,
	evidence controller.RedfishDeliveryEvidence, payload []byte,
) func(string) {
	t.Helper()
	checkRedfishDeliveryEvidenceRoute(t, app, evidence)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != inventoryEventRoot(evidence.Account)+"/"+accounts.RedfishDeliveryEvidencePath {
			t.Errorf("只读发布调用了额外接口: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set(models.BuildRevisionHeader, redfishDeliveryFixtureRevision)
		app.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	archive := reclaimReleaseArchive{dir: t.TempDir()}
	observed := hardware.Observation
	policy := map[string]any{
		"version": 1, "tenant": evidence.Tenant, "project": evidence.Project, "environment": "fixture-bmc",
		"api_base": server.URL, "revision": redfishDeliveryFixtureRevision, "reviewer_public_key": hex.EncodeToString(public),
		"from": from, "until": time.Now().UTC().Truncate(time.Microsecond), "require_api_revision": true, "cases": []any{},
		"redfish_event_deliveries": []map[string]any{{
			"name": "read-only-bmc", "account": evidence.Account, "site": evidence.Site, "principal": evidence.Principal,
			"service_uuid": observed.ServiceUUID, "system_uuid": observed.SystemUUID, "redfish_version": observed.RedfishVersion,
			"bios_version": observed.BIOSVersion, "bmc_firmware_versions": observed.BMCFirmware,
			"schedule_id": strconv.FormatInt(evidence.ScheduleID, 10), "credential_revision": strconv.FormatInt(evidence.CredentialRevision, 10),
			"source_revision": strconv.FormatInt(evidence.SourceRevision, 10), "max_scan_latency_seconds": 30,
		}},
	}
	policyRef := archive.write(t, "policy.json", marshalReclaimReleaseJSON(t, policy))
	delivery := cloud.RedfishDeliveryReport{Version: 1, Verification: "verified", BuildRevision: redfishDeliveryFixtureRevision, RedfishDeliveryEvidence: evidence}
	selection := map[string]any{"version": 1, "cases": []any{}, "redfish_event_deliveries": []map[string]any{{
		"name":         "read-only-bmc",
		"delivery":     archive.write(t, "event.json", payload),
		"verification": archive.write(t, "delivery.json", marshalReclaimReleaseJSON(t, delivery)),
		"hardware":     archive.write(t, "hardware.json", marshalReclaimReleaseJSON(t, hardware)),
	}}}
	flags := []string{evidence.Tenant, evidence.Project, "--policy", filepath.Join(archive.dir, policyRef["path"]), "--artifacts", archive.dir}
	var draft bytes.Buffer
	if err := commands.RunOperationsClient(t.Context(), append([]string{"prepare-release-evidence"}, flags...), server.URL, freshnessToken,
		bytes.NewReader(marshalReclaimReleaseJSON(t, selection)), &draft, server.Client().Transport); err != nil {
		t.Fatalf("以真实主库回执准备只读发布证据失败: %v", err)
	}
	signature := archive.write(t, "signature", ed25519.Sign(private, draft.Bytes()))
	verify := append([]string{"verify-release"}, flags...)
	verify = append(verify, "--signature", filepath.Join(archive.dir, signature["path"]))
	return func(issue string) {
		t.Helper()
		var raw bytes.Buffer
		err := commands.RunOperationsClient(t.Context(), verify, server.URL, freshnessToken, bytes.NewReader(draft.Bytes()), &raw, server.Client().Transport)
		var report struct {
			Passed      bool  `json:"passed"`
			APIRevision bool  `json:"api_revision_verified"`
			Cases       []any `json:"cases"`
			Deliveries  []struct {
				ReceiptID string `json:"receipt_id"`
				Issue     string `json:"issue"`
			} `json:"redfish_event_deliveries"`
		}
		if decodeErr := json.Unmarshal(raw.Bytes(), &report); decodeErr != nil || report.Passed != (issue == "") ||
			(err == nil) != (issue == "") || len(report.Cases) != 0 || len(report.Deliveries) != 1 || report.Deliveries[0].Issue != issue {
			t.Fatalf("只读 Redfish 签验结果与主库回执不匹配: %+v，%v，%v", report, err, decodeErr)
		}
		if issue == "" && (!report.APIRevision || report.Deliveries[0].ReceiptID != evidence.ReceiptID) {
			t.Fatalf("只读 Redfish 签验缺少候选版本或回执绑定: %+v", report)
		}
	}
}

func checkRedfishDeliveryEvidenceRoute(t *testing.T, app http.Handler, evidence controller.RedfishDeliveryEvidence) {
	t.Helper()
	endpoint := inventoryEventRoot(evidence.Account) + "/" + accounts.RedfishDeliveryEvidencePath
	query := url.Values{"site": {evidence.Site}, "principal": {evidence.Principal}, "receipt_id": {evidence.ReceiptID}}.Encode()
	for _, tc := range []struct {
		path   string
		token  string
		status int
	}{
		{endpoint + "?" + query, freshnessToken, http.StatusOK},
		{endpoint + "?" + query, "", http.StatusUnauthorized},
		{endpoint + "?" + query, inventoryEventBridgeToken, http.StatusForbidden},
		{strings.Replace(endpoint, "/compute/", "/shared/", 1) + "?" + query, freshnessToken, http.StatusForbidden},
		{endpoint + "?" + query + "&principal=other", freshnessToken, http.StatusBadRequest},
		{endpoint + "?" + query + "&other=1", freshnessToken, http.StatusBadRequest},
		{endpoint + "?" + strings.Replace(query, url.QueryEscape(evidence.ReceiptID), "raw-event-id", 1), freshnessToken, http.StatusBadRequest},
	} {
		response := scheduleResponse(t, app, http.MethodGet, tc.path, tc.token, "", "", tc.status)
		if response.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("事件核验响应允许被缓存")
		}
		if tc.status == http.StatusOK {
			var live controller.RedfishDeliveryEvidence
			testsupport.DecodeProjectData(t, response, &live)
			if live != evidence {
				t.Fatal("事件核验接口与 CLI 读取了不同的证明")
			}
		} else if strings.Contains(response.Body.String(), "delivery_sha256") {
			t.Fatal("事件核验失败时泄露了回执")
		}
	}
}
