package cloud

import (
	"io"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

type captureOperatorFixture struct {
	provider.InstanceOperator
	observe func(publiccloud.PowerExchangeEvent) bool
}

func (o *captureOperatorFixture) WithPowerExchangeObserver(_, _, _ string, observe func(publiccloud.PowerExchangeEvent) bool) provider.InstanceOperator {
	o.observe = observe
	return o
}

func TestPowerReceiptCaptureScopeAndDuplicateWrite(t *testing.T) {
	now := time.Now().UTC()
	target := PowerReceiptCaptureTarget{Tenant: "tenant", Project: "project", Operation: "operation", Case: "case", PolicySHA256: strings.Repeat("a", 64),
		Provider: provider.TencentCVM, Account: "account", Region: "region", Action: "start", AssetID: "asset",
		ProviderVersion: publiccloud.InstancePowerAPIVersion(provider.TencentCVM), From: now.Add(-time.Minute), Until: now.Add(time.Minute)}
	capture, err := NewPowerReceiptCapture(target)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		edit func(*identity.Scope, *operations.Operation, *string)
	}{
		{"tenant", func(s *identity.Scope, _ *operations.Operation, _ *string) { s.Tenant = "other" }},
		{"project", func(s *identity.Scope, _ *operations.Operation, _ *string) { s.Project = "other" }},
		{"provider", func(_ *identity.Scope, _ *operations.Operation, feed *string) { *feed = provider.HuaweiECS }},
		{"operation", func(_ *identity.Scope, o *operations.Operation, _ *string) { o.ID = "other" }},
		{"account", func(_ *identity.Scope, o *operations.Operation, _ *string) { o.Account = "other" }},
		{"region", func(_ *identity.Scope, o *operations.Operation, _ *string) { o.Region = "other" }},
		{"instance", func(_ *identity.Scope, o *operations.Operation, _ *string) { o.AssetID = "other" }},
		{"kind", func(_ *identity.Scope, o *operations.Operation, _ *string) { o.ResourceKind = provider.BareMetal }},
		{"action", func(_ *identity.Scope, o *operations.Operation, _ *string) { o.Action = "stop" }},
		{"match", func(_ *identity.Scope, _ *operations.Operation, _ *string) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope, name := identity.Scope{Tenant: target.Tenant, Project: target.Project}, target.Provider
			op := operations.Operation{ID: target.Operation, Account: target.Account, Region: target.Region, AssetID: target.AssetID,
				ResourceKind: provider.Instance, Action: target.Action}
			tc.edit(&scope, &op, &name)
			adapter := &captureOperatorFixture{}
			if capture.ObserveOperation(scope, op, name, adapter) != adapter || (adapter.observe != nil) != (tc.name == "match") {
				t.Fatal("capture attached to an unexpected operation")
			}
		})
	}
	write := publiccloud.PowerExchangeEvent{Kind: publiccloud.PowerWriteRequested, At: time.Now().UTC()}
	receipt := publiccloud.PowerExchangeEvent{Kind: publiccloud.PowerWriteAccepted, At: time.Now().UTC()}
	if capture.record(write) || !capture.record(receipt) || capture.record(write) || capture.record(receipt) {
		t.Fatal("capture must discard only the first accepted receipt")
	}
	if err := capture.WriteTrace(io.Discard); err == nil {
		t.Fatal("capture with duplicate writes produced a trace")
	}
}
