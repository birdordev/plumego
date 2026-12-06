package models

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestDatabaseRecoveryDataSamples(t *testing.T) {
	t.Parallel()
	runID := strings.Repeat("a", 32)
	rowA := runID + "|row-a|" + strings.Repeat("1", 64) + "\n"
	rowB := runID + "|row-b|" + strings.Repeat("2", 64) + "\n"
	marker := strings.Repeat("3", 64)
	postCut := runID + "|post-cut|" + marker + "\n"
	stamp := time.Now().UTC()
	baseline, err := DatabaseRecoveryData.CaptureBaseline(strings.NewReader(rowA+rowB), runID, stamp)
	if err != nil {
		t.Fatal(err)
	}
	previousDigest := sha256.Sum256([]byte("cloud-manager/database-recovery-data/v1\n" + rowA + rowB))
	if baseline.SHA256 != hex.EncodeToString(previousDigest[:]) {
		t.Fatal("既有数据库基线摘要发生变化")
	}
	plan := RecoveryDataPlan{Baseline: baseline, RecoveryPoint: stamp.Add(time.Second), PostCutSHA256: marker}
	if _, err := DatabaseRecoveryData.CaptureBaseline(strings.NewReader(rowA+postCut), runID, stamp); err == nil {
		t.Fatal("基线接受了恢复点后的标记")
	}
	for _, tc := range []struct {
		name, source, target string
		ok                   bool
	}{
		{"equal rows despite order and line endings", rowA + rowB + postCut, strings.ReplaceAll(rowB+rowA, "\n", "\r\n"), true},
		{"row lost", rowA + rowB + postCut, rowB, false},
		{"row changed", rowA + rowB + postCut, rowA + strings.Replace(rowB, strings.Repeat("2", 64), strings.Repeat("4", 64), 1), false},
		{"row added", rowA + rowB + postCut, rowA + rowB + strings.Replace(rowB, "row-b", "row-c", 1), false},
		{"data from wrong run", rowA + rowB + postCut, rowA + strings.Replace(rowB, runID, strings.Repeat("f", 32), 1), false},
		{"marker restored after point", rowA + rowB + postCut, rowA + rowB + postCut, false},
		{"source lacks marker", rowA + rowB, rowA + rowB, false},
		{"source has wrong marker", rowA + rowB + strings.Replace(postCut, marker, strings.Repeat("4", 64), 1), rowA + rowB, false},
		{"duplicate row", rowA + rowB + postCut, rowA + rowB + rowB, false},
		{"malformed digest", rowA + rowB + postCut, rowA + strings.Replace(rowB, strings.Repeat("2", 64), "incorrect", 1), false},
		{"no rows", rowA + rowB + postCut, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := DatabaseRecoveryData.VerifySamples(strings.NewReader(tc.source), strings.NewReader(tc.target), plan)
			if (err == nil) != tc.ok {
				t.Fatalf("样本校验结果 %v，期望通过=%t", err, tc.ok)
			}
		})
	}
}

func TestDatabaseRecoveryDataBaselineBound(t *testing.T) {
	t.Parallel()
	var rows strings.Builder
	runID, hash := strings.Repeat("a", 32), strings.Repeat("b", 64)
	for i := range RecoveryDataMaxRows {
		_, _ = fmt.Fprintf(&rows, "%s|%s%04d|%s\n", runID, strings.Repeat("k", 60), i, hash)
	}
	if baseline, err := DatabaseRecoveryData.CaptureBaseline(strings.NewReader(rows.String()), runID, time.Now()); err != nil || baseline.Rows != RecoveryDataMaxRows {
		t.Fatalf("行数上限以内的有效基线变成不可读 %+v %v", baseline, err)
	}
	_, _ = fmt.Fprintf(&rows, "%s|extra|%s\n", runID, hash)
	if _, err := DatabaseRecoveryData.CaptureBaseline(strings.NewReader(rows.String()), runID, time.Now()); err == nil {
		t.Fatal("接受了超过行数上限的基线")
	}
}
