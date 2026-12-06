package commands

import (
	"crypto/tls"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestReleaseLoadBalancerTLSEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, vendor, issue string
		edit                func(*operationReleaseCase, *operations.LoadBalancerTLSEvidenceReport)
		withoutApproval     bool
		withTraffic         bool
	}{
		{name: "tencent-unbound-without-receipt", vendor: provider.TencentCVM},
		{name: "alibaba-listener-native-receipt", vendor: provider.AlibabaECS},
		{name: "huawei-custom-policy", vendor: provider.HuaweiECS},
		{name: "no-explicit-policy", issue: "policy", edit: func(c *operationReleaseCase, _ *operations.LoadBalancerTLSEvidenceReport) { c.LoadBalancerTLS = nil }},
		{name: "wrong-provider-product", issue: "policy", edit: func(c *operationReleaseCase, _ *operations.LoadBalancerTLSEvidenceReport) {
			c.Provider = provider.HuaweiECS
		}},
		{name: "wrong-api-version", issue: "load_balancer_tls_version_unverified", edit: func(_ *operationReleaseCase, r *operations.LoadBalancerTLSEvidenceReport) {
			r.ProviderAPIVersion = "v3"
		}},
		{name: "wrong-listener", issue: "load_balancer_tls_evidence_target_mismatch", edit: func(_ *operationReleaseCase, r *operations.LoadBalancerTLSEvidenceReport) {
			r.Intent.ListenerID = "lsn-other"
		}},
		{name: "wrong-credential-revision", issue: "load_balancer_tls_evidence_target_mismatch", edit: func(_ *operationReleaseCase, r *operations.LoadBalancerTLSEvidenceReport) {
			r.Intent.CredentialRevision++
		}},
		{name: "wrong-live-intent", issue: "load_balancer_tls_intent_mismatch", edit: func(c *operationReleaseCase, _ *operations.LoadBalancerTLSEvidenceReport) {
			c.LoadBalancerTLS.Policy = "another-policy"
		}},
		{name: "absence-is-not-a-receipt", issue: "load_balancer_tls_receipt_unverified", edit: func(c *operationReleaseCase, _ *operations.LoadBalancerTLSEvidenceReport) {
			c.LoadBalancerTLS.Receipt = "absent"
		}},
		{name: "wrong-receipt-digest", issue: "load_balancer_tls_receipt_unverified", edit: func(_ *operationReleaseCase, r *operations.LoadBalancerTLSEvidenceReport) {
			r.ReceiptSHA256 = strings.Repeat("b", 64)
		}},
		{name: "early-readback", issue: "load_balancer_tls_evidence_window_unverified", edit: func(_ *operationReleaseCase, r *operations.LoadBalancerTLSEvidenceReport) {
			r.StartedAt = r.Lifecycle.Dispatch.RecordedAt
		}},
		{name: "unbound-must-be-observed", vendor: provider.TencentCVM, issue: "load_balancer_tls_readback_unverified", edit: func(_ *operationReleaseCase, r *operations.LoadBalancerTLSEvidenceReport) { r.ObservedPolicy = nil }},
		{name: "no-approval", issue: "load_balancer_tls_lifecycle_unverified", withoutApproval: true},
		{name: "approved-traffic", withTraffic: true},
		{name: "missing-traffic", withTraffic: true, issue: "load_balancer_tls_traffic_unverified", edit: func(_ *operationReleaseCase, r *operations.LoadBalancerTLSEvidenceReport) { r.Traffic = nil }},
		{name: "wrong-address", withTraffic: true, issue: "load_balancer_tls_traffic_unverified", edit: func(_ *operationReleaseCase, r *operations.LoadBalancerTLSEvidenceReport) {
			r.Traffic.Plan.Endpoint = netip.MustParseAddrPort("192.0.2.44:443")
		}},
		{name: "replaced-version", withTraffic: true, issue: "load_balancer_tls_traffic_unverified", edit: func(_ *operationReleaseCase, r *operations.LoadBalancerTLSEvidenceReport) {
			r.Traffic.Samples[1] = r.Traffic.Samples[0]
		}},
		{name: "wrong-cipher-for-version", withTraffic: true, issue: "load_balancer_tls_traffic_unverified", edit: func(_ *operationReleaseCase, r *operations.LoadBalancerTLSEvidenceReport) {
			r.Traffic.Samples[1].CipherSuite = tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256
		}},
		{name: "wrong-http-marker", withTraffic: true, issue: "load_balancer_tls_traffic_unverified", edit: func(_ *operationReleaseCase, r *operations.LoadBalancerTLSEvidenceReport) {
			r.Traffic.Samples[0].HTTPBodySHA256 = strings.Repeat("c", 64)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, proof, observation := releaseLoadBalancerTLSFixture(t, tc.vendor)
			if tc.withTraffic {
				proof.Traffic = releaseLoadBalancerTrafficFixture()
				expected := proof.Traffic.Plan
				f.policy.Cases[0].LoadBalancerTLS.Traffic = &expected
			}
			intent, lifecycle := proof.Intent, proof.Lifecycle
			if tc.edit != nil {
				tc.edit(&f.policy.Cases[0], &proof)
			}
			raw := marshalReleasePreflightFixture(t, proof)
			f.records[0].RawResult = releaseArtifact{Path: "tls-result.json", SHA256: releaseSHA256(raw)}
			writeReleaseFixture(t, f.root, f.records[0].RawResult.Path, raw)
			server := serveReleaseFixture(t, f, func(r *http.Request, data any) (int, any) {
				if op, ok := data.(operations.Operation); ok {
					op.ResourceKind, op.LoadBalancerTLSPolicyIntent, op.OutcomeReason = provider.LoadBalancer, &intent, operations.LoadBalancerTLSPolicyObserved
					return http.StatusOK, op
				}
				if strings.HasSuffix(r.URL.Path, "/events") {
					awaiting := operations.OperationEvent{Sequence: 10, Status: "awaiting_approval", RecordedAt: f.policy.From.Add(time.Minute)}
					awaiting.CursorFingerprint = awaiting.CursorFingerprintFor(f.records[0].Operation)
					events := []operations.OperationEvent{lifecycle.Dispatch, observation, lifecycle.Complete}
					if !tc.withoutApproval {
						events = append([]operations.OperationEvent{awaiting, lifecycle.Approval}, events...)
					}
					return http.StatusOK, operations.EventPage{Events: events, NextAfter: lifecycle.Complete.Sequence}
				}
				return http.StatusOK, data
			})
			report, err := f.run(t, server, nil, nil)
			if tc.issue == "" {
				if err != nil || !report.Passed {
					t.Fatalf("release TLS evidence did not pass: %+v %v", report, err)
				}
			} else if err == nil || report.Passed || (tc.issue != "policy" && (len(report.Cases) != 1 || !slices.Contains(report.Cases[0].Issues, tc.issue))) {
				t.Fatalf("missing rejection %q: %+v %v", tc.issue, report, err)
			}
		})
	}
}

func releaseLoadBalancerTrafficFixture() *operations.LoadBalancerTLSTrafficReport {
	key, body := strings.Repeat("a", 64), strings.Repeat("b", 64)
	return &operations.LoadBalancerTLSTrafficReport{
		Plan: operations.LoadBalancerTLSTrafficPlan{Endpoint: netip.MustParseAddrPort("192.0.2.10:443"), ServerName: "sandbox.example.test",
			Versions: []string{"TLS1.2", "TLS1.3"}, LeafSPKISHA256: key,
			HTTPS: &operations.LoadBalancerTLSHTTPSCheck{Path: "/readyz", Status: http.StatusOK, BodySHA256: body}},
		Samples: []operations.LoadBalancerTLSTrafficSample{
			{Version: "TLS1.2", CipherSuite: tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256, LeafSPKISHA256: key, HTTPStatus: http.StatusOK, HTTPBodySHA256: body},
			{Version: "TLS1.3", CipherSuite: tls.TLS_AES_128_GCM_SHA256, LeafSPKISHA256: key, HTTPStatus: http.StatusOK, HTTPBodySHA256: body},
		},
	}
}

func releaseLoadBalancerTLSFixture(t *testing.T, vendor string) (releaseGateFixture, operations.LoadBalancerTLSEvidenceReport, operations.OperationEvent) {
	t.Helper()
	f := newReleaseGateFixture(t)
	f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision = true, true
	f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
	f.policy.Cases, f.records = f.policy.Cases[:1], f.records[:1]
	intent := operations.LoadBalancerTLSPolicyView{
		Product: "alibaba-alb", ListenerID: "lsn-fixture", CurrentPolicy: "tls_cipher_policy_1_2", Policy: "tls_cipher_policy_1_2_strict",
		OwnershipRevision: 5, CredentialRevision: 2,
	}
	asset, receipt := "alb-fixture", "receipt-fixture"
	if vendor == "" {
		vendor = provider.AlibabaECS
	}
	switch vendor {
	case provider.TencentCVM:
		asset, receipt = "lb-fixture", ""
		intent.Product, intent.ListenerID, intent.CurrentPolicy, intent.Policy = "tencent-clb", "", "pz-fixture", ""
		intent.TencentTLS = &provider.TencentCLBTLSSettings{Protocols: "TLSv1.2 TLSv1.3"}
	case provider.HuaweiECS:
		asset = "70000000-0000-4000-8000-000000000001"
		intent.Product, intent.ListenerID = "huawei-elb", "70000000-0000-4000-8000-000000000002"
		intent.CurrentPolicy, intent.Policy = "tls-1-2", "70000000-0000-4000-8000-000000000003"
	}
	version := intent.Change(asset).APIVersion()
	c := &f.policy.Cases[0]
	c.Provider, c.Action, c.ProviderAPIVersion = vendor, loadBalancerTLSReleaseAction, version
	c.Target = &releaseOperationTarget{AssetID: asset, ResourceKind: provider.LoadBalancer}
	c.LoadBalancerTLS = &releaseLoadBalancerTLSCase{LoadBalancerTLSPolicyView: intent, Receipt: "native"}
	var receiptSHA string
	if receipt == "" {
		c.LoadBalancerTLS.Receipt = "absent"
	} else {
		receiptSHA = releaseSHA256([]byte(receipt))
	}
	f.records[0].AssetID, f.records[0].ProviderAPIVersion, f.records[0].ProviderRequestID = asset, version, receipt
	created, completed := f.policy.From.Add(time.Minute), f.policy.From.Add(2*time.Minute)
	lifecycle := operations.OperationEvidenceLifecycle{
		Approval: operations.OperationEvent{Sequence: 11, Status: "queued", RecordedAt: created.Add(time.Second)},
		Dispatch: operations.OperationEvent{Sequence: 12, Status: "applying", RecordedAt: created.Add(2 * time.Second), DispatchWorkerRevision: f.policy.Revision},
		Complete: operations.OperationEvent{Sequence: 14, Status: "succeeded", RecordedAt: completed},
	}
	observing := operations.OperationEvent{Sequence: 13, Status: "observing", RecordedAt: created.Add(3 * time.Second)}
	for _, e := range []*operations.OperationEvent{&lifecycle.Approval, &lifecycle.Dispatch, &lifecycle.Complete, &observing} {
		e.CursorFingerprint = e.CursorFingerprintFor(f.records[0].Operation)
	}
	return f, operations.LoadBalancerTLSEvidenceReport{
		Version: operations.LoadBalancerTLSEvidenceVersion, Tenant: f.policy.Tenant, Project: f.policy.Project, Operation: f.records[0].Operation,
		Provider: vendor, ProviderAPIVersion: version, Account: c.Account, Region: c.Region, AssetID: asset, Intent: intent,
		ReceiptSHA256: receiptSHA, Lifecycle: lifecycle, BuildRevision: f.policy.Revision, StartedAt: completed.Add(time.Second), CheckedAt: completed.Add(2 * time.Second),
		ObservedPolicy: new(intent.Policy), Passed: true,
	}, observing
}
