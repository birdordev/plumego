package models

import (
	"strings"
	"testing"
	"time"
)

func TestCacheRecoveryDataRequiresEveryMarkerRead(t *testing.T) {
	t.Parallel()
	runID := strings.Repeat("a", 32)
	row := func(key, value string, present bool) string {
		t.Helper()
		line, err := CacheRecoverySampleLine(runID, key, []byte(value), present)
		if err != nil {
			t.Fatal(err)
		}
		return line
	}
	sample := row("key-a", "first", true) + row("key-b", "", true)
	markers := row("post-cut-a", "marker a", true) + row("post-cut-b", "marker b", true)
	absentA, absentB := row("post-cut-a", "", false), row("post-cut-b", "", false)
	stamp := time.Now().UTC()
	baseline, err := CacheRecoveryData.CaptureBaseline(strings.NewReader(sample+absentA+absentB), runID, stamp)
	if err != nil || baseline.Rows != 2 {
		t.Fatalf("缓存基线不一致 %+v %v", baseline, err)
	}
	db, err := DatabaseRecoveryData.CaptureBaseline(strings.NewReader(sample), runID, stamp)
	if err != nil || baseline.SHA256 == db.SHA256 {
		t.Fatal("缓存基线与数据库基线必须使用各自的摘要域")
	}
	digest, err := CacheRecoveryMarkerDigest(strings.NewReader(markers), runID)
	if err != nil {
		t.Fatal(err)
	}
	plan := RecoveryDataPlan{Baseline: baseline, RecoveryPoint: stamp, PostCutSHA256: digest}
	for _, tc := range []struct {
		name, source, target string
		ok                   bool
	}{
		{"same keys including an empty value", sample + markers, sample + absentB + absentA, true},
		{"omitted marker read", sample + markers, sample + absentA, false},
		{"wrong marker with same count", sample + markers, sample + absentA + row("post-cut-c", "", false), false},
		{"duplicate marker read", sample + markers, sample + absentA + absentA, false},
		{"source mistakenly used as target", sample + markers, sample + markers, false},
		{"missing source marker", sample + absentA + row("post-cut-b", "marker b", true), sample + absentA + absentB, false},
		{"changed marker value", sample + row("post-cut-a", "wrong", true) + row("post-cut-b", "marker b", true), sample + absentA + absentB, false},
		{"changed target sample", sample + markers, row("key-a", "changed", true) + row("key-b", "", true) + absentA + absentB, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CacheRecoveryData.VerifySamples(strings.NewReader(tc.source), strings.NewReader(tc.target), plan)
			if (err == nil) != tc.ok {
				t.Fatalf("缓存样本校验结果 %v，期望通过=%t", err, tc.ok)
			}
		})
	}
}
