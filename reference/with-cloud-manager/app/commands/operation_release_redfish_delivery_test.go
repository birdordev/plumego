package commands

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/handlers/accounts"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/provider/redfish"
)

func TestAcceptanceSignedRedfishEventDelivery(t *testing.T) {
	t.Run("with-operations", func(t *testing.T) { testAcceptanceSignedRedfishEventDelivery(t, false) })
	t.Run("event-only", func(t *testing.T) { testAcceptanceSignedRedfishEventDelivery(t, true) })
}

func testAcceptanceSignedRedfishEventDelivery(t *testing.T, eventOnly bool) {
	t.Helper()
	f, material := newReleaseRedfishDeliveryFixture(t)
	if eventOnly {
		f.policy.Cases, f.records = nil, nil
	}
	files := material.write(t, f.root)
	var fault atomic.Int32
	server := serveReleaseFixture(t, f, func(_ *http.Request, data any) (int, any) {
		if receipt, ok := data.(controller.RedfishDeliveryEvidence); ok {
			switch fault.Load() {
			case 1:
				return http.StatusForbidden, nil
			case 2:
				receipt.ScanGeneration++
				return http.StatusOK, receipt
			}
		}
		return http.StatusOK, data
	})
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	f.policy.APIBase, f.policy.ReviewerPublicKey = server.URL+"/prefix", hex.EncodeToString(public)
	policyPath := writeReleaseFixture(t, t.TempDir(), "policy.json", marshalReleasePreflightFixture(t, f.policy))
	selection := releaseLifecycleSelection(f.records)
	selection.RedfishEventDeliveries = []releaseRedfishDeliveryArchive{{
		Name: files.Name, Delivery: releaseArtifact{Path: files.Delivery.Path},
		Hardware: releaseArtifact{Path: files.Hardware.Path}, Verification: releaseArtifact{Path: files.Verification.Path},
	}}
	var draft bytes.Buffer
	if err := runReleaseSelection(t, server, f.root, policyPath, selection, &draft); err != nil {
		t.Fatal(err)
	}
	var bundle signedOperationEvidence
	if err := json.Unmarshal(draft.Bytes(), &bundle); err != nil || len(bundle.RedfishEventDeliveries) != 1 || bundle.RedfishEventDeliveries[0] != files {
		t.Fatalf("prepared draft omitted signed event originals: %+v %v", bundle.RedfishEventDeliveries, err)
	}
	signaturePath := writeReleaseFixture(t, t.TempDir(), "signature", ed25519.Sign(private, draft.Bytes()))
	verify := func() (operationReleaseReport, error) {
		var output bytes.Buffer
		args := []string{"verify-release", "lab", "compute", "--policy", policyPath, "--artifacts", f.root, "--signature", signaturePath}
		err := RunOperationsClient(t.Context(), args, server.URL+"/prefix", releaseFixtureToken,
			bytes.NewReader(draft.Bytes()), &output, server.Client().Transport)
		var result operationReleaseReport
		if output.Len() != 0 {
			if decodeErr := json.Unmarshal(output.Bytes(), &result); decodeErr != nil {
				t.Fatal(decodeErr)
			}
		}
		return result, err
	}
	if result, err := verify(); err != nil || !result.Passed || len(result.RedfishEventDeliveries) != 1 ||
		result.RedfishEventDeliveries[0].ReceiptID != material.report.ReceiptID || result.APIRevisionVerified == nil || !*result.APIRevisionVerified {
		t.Fatalf("signed delivery evidence was rejected: %+v %v", result.RedfishEventDeliveries, err)
	}
	for i, issue := range []string{"redfish_event_delivery_live_receipt_unverified", "redfish_event_delivery_live_receipt_mismatch"} {
		fault.Store(int32(i + 1))
		if result, err := verify(); err == nil || result.Passed || len(result.RedfishEventDeliveries) != 1 || result.RedfishEventDeliveries[0].Issue != issue {
			t.Fatalf("live receipt failure was not identified as %s: %+v %v", issue, result.RedfishEventDeliveries, err)
		}
		var rejected bytes.Buffer
		if err := runReleaseSelection(t, server, f.root, policyPath, selection, &rejected); err == nil || rejected.Len() != 0 || !strings.Contains(err.Error(), issue) {
			t.Fatalf("live receipt failure created a signing draft: length=%d error=%v", rejected.Len(), err)
		}
	}
	fault.Store(0)
	writeReleaseFixture(t, f.root, files.Delivery.Path, []byte(`{"Events":[]}`))
	if result, err := verify(); err == nil || result.Passed || len(result.RedfishEventDeliveries) != 1 ||
		result.RedfishEventDeliveries[0].Issue != "redfish_event_delivery_payload_unverified" {
		t.Fatalf("archive substitution was not rejected: %+v %v", result.RedfishEventDeliveries, err)
	}
}

func TestReleaseRedfishEventDeliveryRejectsMismatchedEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		edit        func(*releaseGateFixture, *releaseRedfishDeliveryMaterial)
	}{
		{"different-origin-even-if-resigned", "redfish_event_delivery_payload_unverified", func(_ *releaseGateFixture, m *releaseRedfishDeliveryMaterial) {
			m.body = strings.Replace(m.body, "/Systems/fixture", "/Systems/other", 1)
		}},
		{"wrong-credentials", "redfish_event_delivery_report_unverified", func(_ *releaseGateFixture, m *releaseRedfishDeliveryMaterial) {
			m.report.CredentialRevision++
		}},
		{"old-lease", "redfish_event_delivery_report_unverified", func(_ *releaseGateFixture, m *releaseRedfishDeliveryMaterial) {
			m.report.ScanFence = m.report.ReceiptFence
		}},
		{"deadline", "redfish_event_delivery_report_unverified", func(_ *releaseGateFixture, m *releaseRedfishDeliveryMaterial) {
			m.report.ScanCompletedAt = m.report.AcceptedAt.Add(61 * time.Second)
		}},
		{"firmware", "redfish_event_delivery_hardware_unverified", func(_ *releaseGateFixture, m *releaseRedfishDeliveryMaterial) {
			m.hardware.Observation.BMCFirmware = []string{"8.0.0"}
		}},
		{"no-approved-api-build", "", func(f *releaseGateFixture, _ *releaseRedfishDeliveryMaterial) {
			f.policy.RequireAPIRevision = false
		}},
		{"legacy-receipt-without-digest", "redfish_event_delivery_report_unverified", func(_ *releaseGateFixture, m *releaseRedfishDeliveryMaterial) {
			m.report.DeliverySHA256 = ""
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, material := newReleaseRedfishDeliveryFixture(t)
			tc.edit(&f, &material)
			files := material.write(t, f.root)
			report, err := f.run(t, serveReleaseFixture(t, f, nil), func(payload []byte) []byte {
				var bundle signedOperationEvidence
				if err := json.Unmarshal(payload, &bundle); err != nil {
					t.Fatal(err)
				}
				bundle.RedfishEventDeliveries = []releaseRedfishDeliveryArchive{files}
				return marshalReleasePreflightFixture(t, bundle)
			}, nil)
			if err == nil || report.Passed {
				t.Fatalf("mismatched evidence passed: %+v", report)
			}
			if tc.issue != "" && (len(report.RedfishEventDeliveries) != 1 || report.RedfishEventDeliveries[0].Issue != tc.issue) {
				t.Fatalf("missing %s: %+v %v", tc.issue, report.RedfishEventDeliveries, err)
			}
		})
	}
}

type releaseRedfishDeliveryMaterial struct {
	body     string
	hardware cloud.RedfishHardwareEvidence
	report   cloud.RedfishDeliveryReport
}

func newReleaseRedfishDeliveryFixture(t *testing.T) (releaseGateFixture, releaseRedfishDeliveryMaterial) {
	t.Helper()
	f := newReleaseGateFixture(t)
	f.policy.RequireAPIRevision = true
	f.headers = func(_ *http.Request, h http.Header) { h.Set(models.BuildRevisionHeader, f.policy.Revision) }
	p := releaseRedfishDeliveryPolicy{
		Name: "event-site-a", Account: "redfish-a", Site: "site-a", Principal: "bmc-source",
		ServiceUUID: "132143db-0590-4431-bb0c-9350dab1c8d8", SystemUUID: "2f4611ac-3a65-4ceb-84d2-7b358db30d91",
		RedfishVersion: "1.18.0", BMCFirmware: []string{"7.1.0"}, ScheduleID: 5, CredentialRevision: 6, SourceRevision: 7, MaxScanLatencySeconds: 60,
	}
	f.policy.RedfishEventDeliveries = []releaseRedfishDeliveryPolicy{p}
	remote := "redfish:" + p.ServiceUUID + ":" + p.Site
	body := `{"Context":"` + remote + `","Events":[{"EventId":"delivery-fixture","OriginOfCondition":{"@odata.id":"/redfish/v1/Systems/fixture"}}]}`
	var delivery redfish.EventDelivery
	if err := json.Unmarshal([]byte(body), &delivery); err != nil {
		t.Fatal(err)
	}
	digest, err := delivery.Digest()
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := redfish.InventoryEventReceiptID(remote, "delivery-fixture")
	if err != nil {
		t.Fatal(err)
	}
	accepted := f.policy.From.Add(3 * time.Minute)
	material := releaseRedfishDeliveryMaterial{body: body,
		hardware: cloud.RedfishHardwareEvidence{
			Version: 1, Tenant: f.policy.Tenant, Project: f.policy.Project, Provider: "redfish", Account: p.Account, Site: p.Site,
			BuildRevision: f.policy.Revision, CredentialRevision: p.CredentialRevision, OwnershipRevision: 1,
			StartedAt: accepted.Add(-40 * time.Second), CheckedAt: accepted.Add(-10 * time.Second),
			Observation: redfish.HardwareObservation{ServiceUUID: p.ServiceUUID, SystemUUID: p.SystemUUID,
				RedfishVersion: p.RedfishVersion, BIOSVersion: p.BIOSVersion, BMCFirmware: p.BMCFirmware, PowerState: "on"},
		},
		report: cloud.RedfishDeliveryReport{Version: 1, Verification: "verified", BuildRevision: f.policy.Revision,
			RedfishDeliveryEvidence: controller.RedfishDeliveryEvidence{
				Tenant: f.policy.Tenant, Project: f.policy.Project, Account: p.Account, Site: p.Site, Principal: p.Principal,
				ScheduleID: p.ScheduleID, CredentialRevision: p.CredentialRevision, SourceRevision: p.SourceRevision,
				ReceiptID: receipt, DeliverySHA256: digest, ReceiptFence: 4, ScanFence: 5, ScanGeneration: 2,
				AcceptedAt: accepted, ScanStartedAt: accepted.Add(time.Second), ScanCompletedAt: accepted.Add(3 * time.Second),
			}},
	}
	f.additionalRead = func(r *http.Request) any {
		if r.URL.Path != "/prefix/v1/tenants/lab/projects/compute/cloud-accounts/"+p.Account+"/"+accounts.RedfishDeliveryEvidencePath {
			return nil
		}
		want := url.Values{"site": {p.Site}, "principal": {p.Principal}, "receipt_id": {material.report.ReceiptID}}
		if r.URL.RawQuery != want.Encode() {
			t.Errorf("Redfish receipt lookup expanded its scope: %s", r.URL.RawQuery)
			return nil
		}
		return material.report.RedfishDeliveryEvidence
	}
	return f, material
}

func (m releaseRedfishDeliveryMaterial) write(t *testing.T, root string) releaseRedfishDeliveryArchive {
	t.Helper()
	write := func(name string, data []byte) releaseArtifact {
		writeReleaseFixture(t, root, name, data)
		return releaseArtifact{Path: name, SHA256: releaseSHA256(data)}
	}
	return releaseRedfishDeliveryArchive{
		Name: "event-site-a", Delivery: write("fixture-redfish-event.json", []byte(m.body)),
		Hardware:     write("fixture-redfish-hardware.json", marshalReleasePreflightFixture(t, m.hardware)),
		Verification: write("fixture-redfish-delivery.json", marshalReleasePreflightFixture(t, m.report)),
	}
}
