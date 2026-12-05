package publiccloud

import (
	"strings"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestDecodeBucketReplication(t *testing.T) {
	const (
		enabled  = "<Rule><Status>Enabled</Status></Rule>"
		disabled = "<Rule><Status>Disabled</Status></Rule>"
		closing  = "<Rule><Status>closing</Status></Rule>"
	)
	for _, test := range []struct {
		name, vendor, rules string
		state               provider.BucketReplication
	}{
		{"cos-disabled", provider.TencentCVM, "<Role>role</Role>" + disabled, provider.BucketReplicationInactive},
		{"cos-enabled", provider.TencentCVM, enabled + disabled, provider.BucketReplicationActive},
		{"obs-prefixed", provider.HuaweiECS, "<Agency>agency</Agency>" + disabled + enabled, provider.BucketReplicationActive},
		{"oss-closing", provider.AlibabaECS, closing, provider.BucketReplicationTransitioning},
		{"oss-doing", provider.AlibabaECS, closing + "<Rule><Status>doing</Status><RTC><Status>disabled</Status></RTC></Rule>", provider.BucketReplicationActive},
		{"empty", provider.HuaweiECS, "", ""},
		{"duplicate", provider.TencentCVM, "<Rule><Status>Disabled</Status><Status>Enabled</Status></Rule>", ""},
		{"nested", provider.HuaweiECS, "<Rule><Status>Disabled<Unexpected/></Status></Rule>", ""},
		{"unknown-after-enabled", provider.TencentCVM, enabled + "<Rule><Status>Unexpected</Status></Rule>", ""},
		{"unknown-root-element", provider.HuaweiECS, disabled + "<Unexpected/>", ""},
		{"oversized", provider.TencentCVM, disabled + "<Role>" + strings.Repeat("a", 1<<20) + "</Role>", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			value, err := decodeBucketReplication(test.vendor, strings.NewReader(
				`<ReplicationConfiguration xmlns="https://fixture.example/replication">`+test.rules+"</ReplicationConfiguration>"))
			if test.state == "" {
				if !provider.IsFailure(err, provider.InvalidResponse) {
					t.Fatalf("unexpected parser result: %q, %v", value, err)
				}
			} else if value != test.state || err != nil {
				t.Fatalf("unexpected parser result: %q, %v", value, err)
			}
		})
	}
}
