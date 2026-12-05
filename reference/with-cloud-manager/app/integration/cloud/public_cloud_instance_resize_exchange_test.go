package cloudtest

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestPriorityCloudResizeExchange(t *testing.T) {
	for _, target := range []struct{ vendor, account, region, id string }{
		{provider.TencentCVM, "100000000001", "ap-guangzhou", "ins-fixture"},
		{provider.AlibabaECS, "1000000000000002", "cn-hangzhou", "i-fixture"},
		{provider.HuaweiECS, "1234567890abcdef1234567890abcdef", "cn-north-4", "30000000-0000-4000-8000-000000000010"},
	} {
		for _, source := range []string{"native", "audit"} {
			t.Run(target.vendor+"/"+source, func(t *testing.T) {
				t.Parallel()
				f := &instanceResizeFixture{vpcCreationFixture: vpcCreationFixture{vendor: target.vendor, account: target.account, region: target.region},
					id: target.id, original: "initial.large", target: "target.xlarge"}
				server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.handle(t, w, r) }))
				t.Cleanup(server.Close)
				endpoint, err := url.Parse(server.URL)
				if err != nil {
					t.Fatal(err)
				}
				cfg := publiccloud.Config{AccountID: f.account, Regions: []string{f.region}, InstanceResizeSizes: []string{f.target}}
				if f.vendor == provider.HuaweiECS {
					cfg.ProjectID, cfg.IAMToken = fixtureHuaweiProject, fixtureHuaweiIAM
				} else {
					cfg.AccessKeyID, cfg.AccessKeySecret, cfg.SecurityToken = fixtureLaunchKey, fixtureLaunchSecret, fixtureLaunchSession
				}
				client, err := publiccloud.Connect(t.Context(), f.vendor, cfg, cloudFixtureTransport{endpoint, server.Client().Transport})
				if err != nil {
					t.Fatal(err)
				}
				change := provider.InstanceResize{ID: f.id, CurrentType: f.original, TargetType: f.target, AcceptAutoStart: f.vendor == provider.TencentCVM}
				scope := provider.Scope{Provider: f.vendor, Region: f.region, Kind: provider.Instance, RemoteIdentity: f.remoteIdentity()}
				var wire []publiccloud.ResizeExchangeEvent
				audit := source == "audit"
				resizer, ok := client.WithResizeExchangeObserver(f.region, change, audit, func(event publiccloud.ResizeExchangeEvent) {
					wire = append(wire, event)
				}).(provider.InstanceResizer)
				if !ok {
					t.Fatal("observer lost resize capabilities")
				}
				wrong := change
				wrong.TargetType = "unapproved.xlarge"
				if plan, err := resizer.PrepareInstanceResize(t.Context(), scope, wrong); !provider.IsFailure(err, provider.InvalidResponse) || plan.Apply != nil {
					t.Fatalf("unexpected resize for a different configuration: %v", err)
				}
				plan, err := resizer.PrepareInstanceResize(t.Context(), scope, change)
				if err != nil || plan.Apply == nil || len(wire) != 0 {
					t.Fatalf("resize setup did not remain read only: %v", err)
				}
				dispatched := time.Now().UTC().Add(-time.Second)
				receipt, err := plan.Apply(t.Context())
				switch {
				case !audit:
					if err != nil || receipt.RequestID != instanceResizeReceipt || receipt.TraceRequestID != "" {
						t.Fatalf("native resize receipt: %+v %v", receipt, err)
					}
				case f.vendor == provider.HuaweiECS:
					if err != nil || receipt.RequestID != "" || receipt.TraceRequestID != fixtureHuaweiResizeRequestID {
						t.Fatalf("Huawei audit resize receipt: %+v %v", receipt, err)
					}
				default:
					if !provider.IsFailure(err, provider.OutcomeUnknown) || receipt.RequestID != "" || receipt.TraceRequestID != "" {
						t.Fatalf("audit resize receipt: %+v %v", receipt, err)
					}
				}
				observed, err := resizer.ObserveInstanceResize(t.Context(), scope, change, provider.InstanceResizeEvidence{RequestID: receipt.RequestID,
					PreviousRequestID: plan.PreviousRequestID, AuditMarker: plan.AuditMarker, DispatchedAt: dispatched,
					TraceRequestID: receipt.TraceRequestID, TraceAcceptedAt: dispatched})
				if err != nil || observed.Result != provider.ActionSucceeded || observed.RecoveredFromAudit != audit || f.sends.Load() != 1 {
					t.Fatalf("resize observation: %+v sends=%d %v", observed, f.sends.Load(), err)
				}
				digest := sha256.Sum256([]byte(instanceResizeReceipt))
				hash := hex.EncodeToString(digest[:])
				if len(wire) != 3 || wire[0].Kind != publiccloud.ResizeWriteRequested || wire[0].ReceiptSHA256 != "" ||
					wire[1].Kind != publiccloud.ResizeWriteAccepted || wire[1].ReceiptSHA256 != hash || wire[1].At.Before(wire[0].At) ||
					wire[2].Kind != publiccloud.ResizeReadObserved || wire[2].ReceiptSHA256 != hash || wire[2].FromAudit != audit ||
					wire[2].PowerState == "" || wire[2].At.Before(wire[1].At) {
					t.Fatalf("unexpected resize exchange: %+v", wire)
				}
			})
		}
	}
}
