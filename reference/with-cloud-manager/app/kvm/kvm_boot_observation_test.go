package kvmapp

import (
	"context"
	"errors"
	"net/url"
	"testing"
)

func TestObserveHostBootEvidenceFlag(t *testing.T) {
	target := &url.URL{Scheme: "https", Host: "cloud.example.test"}
	for _, tc := range []struct {
		flag string
		ok   bool
	}{{"", true}, {kvmBootEvidenceFlag, true}, {"--unknown", false}} {
		args := []string{"observe-host", "tenant", "project", "site", "host", "1"}
		if tc.flag != "" {
			args = append(args, tc.flag)
		}
		plan, err := PlanKVMRequest(target, args)
		if (err == nil) != tc.ok || (tc.ok && plan.Target.String() != "https://cloud.example.test/v1/tenants/tenant/projects/project/kvm/sites/site/hosts/host") {
			t.Fatalf("unexpected observe-host plan for %q: %+v %v", tc.flag, plan, err)
		}
	}
}

func TestKVMBootEvidenceRejectsInvalidKernelIdentity(t *testing.T) {
	for _, tc := range []struct {
		value string
		err   error
	}{
		{value: "00000000-0000-0000-0000-000000000000"},
		{value: "bad boot identifier"},
		{value: "94724d8c-fdd9-4385-9b7e-3fbc0cb3326c\n", err: errors.New("unreadable")},
	} {
		probe := KVMProbe{ReadBootID: func(context.Context) ([]byte, error) { return []byte(tc.value), tc.err }}
		if digest, err := probe.bootEvidence(t.Context(), "host"); err == nil || digest != "" {
			t.Fatalf("invalid boot observation retained: %q %v", digest, err)
		}
	}
}
