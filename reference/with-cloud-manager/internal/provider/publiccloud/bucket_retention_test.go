package publiccloud

import (
	"io"
	"strings"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestDecodeBucketRetention(t *testing.T) {
	const (
		lock = "<ObjectLockEnabled>Enabled</ObjectLockEnabled>"
		worm = "<ObjectWormEnabled>Enabled</ObjectWormEnabled>"
	)
	objectLock := func(fields string) string {
		return `<ObjectLockConfiguration xmlns="https://fixture.example/obs">` + fields + "</ObjectLockConfiguration>"
	}
	objectWorm := func(fields string) string {
		return "<ObjectWormConfiguration>" + fields + "</ObjectWormConfiguration>"
	}
	bucketWorm := func(fields string) string {
		return "<WormConfiguration>" + fields + "</WormConfiguration>"
	}
	rule := func(fields string) string {
		return "<Rule><DefaultRetention>" + fields + "</DefaultRetention></Rule>"
	}
	for _, test := range []struct {
		name, xml string
		decode    func(io.Reader) (provider.BucketRetention, error)
		want      provider.BucketRetention
	}{
		{"cos no default", objectLock(lock), decodeBucketObjectLock, provider.BucketRetention{State: provider.BucketRetentionObjectLock}},
		{"cos explicitly empty rule", objectLock(lock + "<Rule/>"), decodeBucketObjectLock, provider.BucketRetention{State: provider.BucketRetentionObjectLock}},
		{"obs days boundary", objectLock(lock + rule("<Days>36500</Days><Mode>COMPLIANCE</Mode>")), decodeBucketObjectLock,
			provider.BucketRetention{State: provider.BucketRetentionObjectLock, Period: 36500, Unit: "days"}},
		{"obs years", objectLock(lock + rule("<Mode>COMPLIANCE</Mode><Years>100</Years>")), decodeBucketObjectLock,
			provider.BucketRetention{State: provider.BucketRetentionObjectLock, Period: 100, Unit: "years"}},
		{"oss object no default", objectWorm(worm), decodeOSSObjectWorm, provider.BucketRetention{State: provider.BucketRetentionObjectLock}},
		{"oss object days", objectWorm(worm + rule("<Mode>COMPLIANCE</Mode><Days>21</Days>")), decodeOSSObjectWorm,
			provider.BucketRetention{State: provider.BucketRetentionObjectLock, Period: 21, Unit: "days"}},
		{"oss bucket awaiting lock", bucketWorm("<State>InProgress</State><RetentionPeriodInDays>90</RetentionPeriodInDays><WormId>private</WormId>"), decodeOSSBucketWorm,
			provider.BucketRetention{State: provider.BucketRetentionInProgress, Period: 90, Unit: "days"}},
		{"oss bucket locked", bucketWorm("<State>Locked</State><RetentionPeriodInDays>25550</RetentionPeriodInDays>"), decodeOSSBucketWorm,
			provider.BucketRetention{State: provider.BucketRetentionLocked, Period: 25550, Unit: "days"}},
		{"duplicate switch", objectLock(lock + lock), decodeBucketObjectLock, provider.BucketRetention{}},
		{"wrong root", objectWorm(worm), decodeBucketObjectLock, provider.BucketRetention{}},
		{"wrong flag", objectWorm(lock), decodeOSSObjectWorm, provider.BucketRetention{}},
		{"both units", objectLock(lock + rule("<Mode>COMPLIANCE</Mode><Years>100</Years><Days>90</Days>")), decodeBucketObjectLock, provider.BucketRetention{}},
		{"unverified mode", objectLock(lock + rule("<Mode>GOVERNANCE</Mode><Days>90</Days>")), decodeBucketObjectLock, provider.BucketRetention{}},
		{"nested state", bucketWorm("<State>Locked<Note/></State><RetentionPeriodInDays>90</RetentionPeriodInDays>"), decodeOSSBucketWorm, provider.BucketRetention{}},
		{"bucket duration too long", bucketWorm("<State>Locked</State><RetentionPeriodInDays>25551</RetentionPeriodInDays>"), decodeOSSBucketWorm, provider.BucketRetention{}},
		{"trailing document", bucketWorm("<State>Locked</State><RetentionPeriodInDays>90</RetentionPeriodInDays>") + "<Next/>", decodeOSSBucketWorm, provider.BucketRetention{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := test.decode(strings.NewReader(test.xml))
			if test.want.Valid() {
				if err != nil || got != test.want {
					t.Fatalf("retention result = %+v, err=%v, want %+v", got, err, test.want)
				}
			} else if !provider.IsFailure(err, provider.InvalidResponse) {
				t.Fatalf("unexpected retention parser result: %+v, err=%v", got, err)
			}
		})
	}
}
