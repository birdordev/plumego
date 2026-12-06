package cloudtest

import (
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

type cacheRecoveryReleaseFixture struct {
	Control operations.CacheRecoveryEvidenceReport
	recoveryDataReleaseFixture
}

func captureCacheRecoveryFixtureData(t *testing.T, control operations.CacheRecoveryEvidenceReport) cacheRecoveryReleaseFixture {
	t.Helper()
	const runID = "007b385b114a4577a446ed52a645b4d4"
	row := func(key, value string, present bool) string {
		t.Helper()
		line, err := models.CacheRecoverySampleLine(runID, key, []byte(value), present)
		if err != nil {
			t.Fatal(err)
		}
		return line
	}
	rows := row("order-a", "test-order-paid", true) + row("order-b", "\x00\xff", true)
	markers := row("post-cut-a", "committed-after-recovery-point", true) + row("post-cut-b", "committed-on-another-shard", true)
	target := rows + row("post-cut-a", "", false) + row("post-cut-b", "", false)
	cut := control.Lifecycle.Dispatch.RecordedAt.Add(-time.Minute)
	baseline, err := models.CacheRecoveryData.CaptureBaseline(strings.NewReader(rows), runID, cut.Add(-time.Second))
	if err != nil {
		t.Fatal(err)
	}
	digest, err := models.CacheRecoveryMarkerDigest(strings.NewReader(markers), runID)
	if err != nil {
		t.Fatal(err)
	}
	plan := models.RecoveryDataPlan{Baseline: baseline, RecoveryPoint: cut, PostCutSHA256: digest}
	return cacheRecoveryReleaseFixture{
		Control: control, recoveryDataReleaseFixture: attestRecoveryDataFixture(t, models.CacheRecoveryData, control, plan, []byte(rows+markers), []byte(target)),
	}
}
