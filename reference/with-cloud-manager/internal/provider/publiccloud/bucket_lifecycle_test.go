package publiccloud

import (
	"strings"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestDecodeBucketLifecycle(t *testing.T) {
	const (
		on  = "<Status>Enabled</Status>"
		off = "<Status>Disabled</Status>"
	)
	for _, test := range []struct {
		name, vendor, rules string
		want                provider.BucketLifecycle
	}{
		{
			name: "cos access frequency with repeated transitions", vendor: provider.TencentCVM,
			rules: "<Rule>" + on + "<Transition><AccessFrequency><RecentDays>30</RecentDays><AccessCountLessThan>1</AccessCountLessThan></AccessFrequency><StorageClass>STANDARD_IA</StorageClass></Transition>" +
				"<Transition><Days>0</Days><StorageClass>ARCHIVE</StorageClass></Transition>" +
				"<AbortIncompleteMultipartUpload><DaysAfterInitiation>7</DaysAfterInitiation></AbortIncompleteMultipartUpload></Rule>",
			want: provider.BucketLifecycle{Status: provider.BucketLifecycleActive, EnabledRules: 1, TransitionRules: 1, MultipartCleanupRules: 1},
		},
		{
			name: "oss date and access tracking", vendor: provider.AlibabaECS,
			rules: "<Rule>" + on + "<AtimeBase>1631698332</AtimeBase><Expiration><CreatedBeforeDate>2025-01-01T00:00:00.000Z</CreatedBeforeDate>" +
				"<ExpiredObjectDeleteMarker>false</ExpiredObjectDeleteMarker></Expiration>" +
				"<NoncurrentVersionTransition><NoncurrentDays>10</NoncurrentDays><StorageClass>IA</StorageClass><IsAccessTime>true</IsAccessTime></NoncurrentVersionTransition>" +
				"<AbortMultipartUpload><Days>7</Days></AbortMultipartUpload></Rule>",
			want: provider.BucketLifecycle{Status: provider.BucketLifecycleActive, EnabledRules: 1, CurrentExpirationRules: 1, TransitionRules: 1, MultipartCleanupRules: 1},
		},
		{
			name: "obs historical expiry and marker cleanup", vendor: provider.HuaweiECS,
			rules: "<Rule>" + on + "<Expiration><ExpiredObjectDeleteMarker>true</ExpiredObjectDeleteMarker></Expiration>" +
				"<NoncurrentVersionExpiration><NoncurrentDays>5</NoncurrentDays></NoncurrentVersionExpiration></Rule>" +
				"<Rule>" + off + "<Expiration><Days>1</Days></Expiration></Rule>",
			want: provider.BucketLifecycle{Status: provider.BucketLifecycleActive, EnabledRules: 1, DisabledRules: 1, PreviousExpirationRules: 1, DeleteMarkerRules: 1},
		},
		{
			name: "all rules disabled", vendor: provider.HuaweiECS,
			rules: "<Rule>" + off + "<Expiration><Days>5</Days></Expiration></Rule>",
			want:  provider.BucketLifecycle{Status: provider.BucketLifecycleInactive, DisabledRules: 1},
		},
		{name: "empty successful document", vendor: provider.TencentCVM},
		{name: "duplicate status", vendor: provider.TencentCVM, rules: "<Rule>" + on + off + "</Rule>"},
		{name: "unsupported action", vendor: provider.TencentCVM, rules: "<Rule>" + on + "<Unknown/></Rule>"},
		{name: "invalid date", vendor: provider.AlibabaECS, rules: "<Rule>" + on + "<Expiration><CreatedBeforeDate>2025-13-01T00:00:00Z</CreatedBeforeDate></Expiration></Rule>"},
		{name: "duplicate days", vendor: provider.AlibabaECS, rules: "<Rule>" + on + "<Expiration><Days>30</Days><Days>45</Days></Expiration></Rule>"},
		{name: "nested expiry", vendor: provider.HuaweiECS, rules: "<Rule>" + on + "<Expiration><Days><Count>3</Count></Days></Expiration></Rule>"},
		{
			name: "obs explicit false deletion marker", vendor: provider.HuaweiECS,
			rules: "<Rule>" + on + "<Expiration><ExpiredObjectDeleteMarker>false</ExpiredObjectDeleteMarker></Expiration></Rule>",
			want:  provider.BucketLifecycle{Status: provider.BucketLifecycleActive, EnabledRules: 1},
		},
		{name: "oss false marker requires an expiration trigger", vendor: provider.AlibabaECS, rules: "<Rule>" + on + "<Expiration><ExpiredObjectDeleteMarker>false</ExpiredObjectDeleteMarker></Expiration></Rule>"},
		{name: "enabled rule without any action", vendor: provider.HuaweiECS, rules: "<Rule>" + on + "<Filter/></Rule>"},
		{name: "wrong vendor multipart command", vendor: provider.HuaweiECS, rules: "<Rule>" + on + "<AbortMultipartUpload><Days>7</Days></AbortMultipartUpload></Rule>"},
		{name: "oversized body", vendor: provider.HuaweiECS, rules: "<Rule>" + off + "<Prefix>" + strings.Repeat("a", 1<<20) + "</Prefix></Rule>"},
	} {
		t.Run(test.name, func(t *testing.T) {
			doc := `<LifecycleConfiguration xmlns="https://fixture.example/lifecycle">` + test.rules + "</LifecycleConfiguration>"
			got, err := decodeBucketLifecycle(test.vendor, strings.NewReader(doc))
			if test.want.Valid() {
				if err != nil || got != test.want {
					t.Fatalf("lifecycle summary = %+v, err=%v, want %+v", got, err, test.want)
				}
			} else if !provider.IsFailure(err, provider.InvalidResponse) {
				t.Fatalf("unexpected lifecycle parser result: %+v, err=%v", got, err)
			}
		})
	}
}
