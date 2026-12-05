package cloudtest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/controller"
)

func assertSignedOverlapPeerClaims(t *testing.T, dispatch json.RawMessage, overlapClaims int, issue string) {
	t.Helper()
	var report struct {
		Cohorts []struct {
			Policy        commands.DispatchCohort     `json:"policy"`
			Observed      commands.DispatchWaitStats  `json:"observed"`
			OverlapClaims *commands.DispatchWaitStats `json:"export_overlap_claims"`
			Issues        []string                    `json:"issues"`
		} `json:"cohorts"`
	}
	if err := json.Unmarshal(dispatch, &report); err != nil {
		t.Fatal(err)
	}
	for _, cohort := range report.Cohorts {
		if cohort.Policy.Tenant != "export-peer" {
			continue
		}
		if cohort.Observed.Claims != 1 || cohort.Observed.P95 > 1000 || cohort.OverlapClaims == nil ||
			cohort.OverlapClaims.Claims != overlapClaims || strings.Join(cohort.Issues, ",") != issue ||
			(overlapClaims == 1 && *cohort.OverlapClaims != cohort.Observed) {
			t.Fatalf("低流量租户的全窗或同窗领取数、等待时延有误: %+v / %+v", cohort, cohort.OverlapClaims)
		}
		return
	}
	t.Fatalf("发布核验缺少低流量租户: %s", dispatch)
}

func assertSignedOverlapPeerPressureRejected(t *testing.T, server *httptest.Server, capacity capacityReleaseFixture,
	ops []releaseOperationFixture, until time.Time,
) {
	t.Helper()
	capacity.DispatchLog = moveSignedOverlapPeerClaimAfterExports(t, capacity)
	args, evidence := operationReleaseFixture(t, server.URL, ops[0].Provider, ops[0].Operation, capacity.From, until,
		operationReleaseFixtureOptions{Capacity: &capacity, AdditionalOperations: ops[1:]})
	prepare := append([]string{"prepare-release-evidence"}, args[1:7]...)
	selection, _ := signedOverlapCapacitySelection(t, evidence)
	var draft bytes.Buffer
	err := commands.RunOperationsClient(t.Context(), prepare, server.URL, pitrServiceToken, bytes.NewReader(selection), &draft, server.Client().Transport)
	if err == nil || draft.Len() != 0 || !strings.Contains(err.Error(), "capacity_dispatch_failed") {
		t.Fatalf("低流量租户只在导出结束后领取，待签命令应拒绝: %v", err)
	}
	const issue = "inventory_dispatch_peer_overlap_minimum_claims_not_met"
	assertSignedOverlapPeerClaims(t, verifyCapacityRelease(t, server, args, evidence, issue), 0, issue)
}

func moveSignedOverlapPeerClaimAfterExports(t *testing.T, capacity capacityReleaseFixture) []byte {
	t.Helper()
	var assets commands.AssetCapacityEvidence
	if err := json.Unmarshal(capacity.AssetReport, &assets); err != nil || assets.ExportPressure == nil {
		t.Fatalf("资产报告缺少导出时间线: %v", err)
	}
	var finished time.Time
	for _, attempt := range assets.ExportPressure.Attempts {
		if attempt.FinishedAt.After(finished) {
			finished = attempt.FinishedAt
		}
	}
	claimedAt := finished.Truncate(time.Microsecond).Add(time.Microsecond)
	if finished.IsZero() || !claimedAt.Before(capacity.Until) {
		t.Fatalf("容量窗口内缺少导出结束后的对照区间: %s / %s", finished, capacity.Until)
	}
	var output bytes.Buffer
	scanner := bufio.NewScanner(bytes.NewReader(capacity.DispatchLog))
	moved := 0
	for scanner.Scan() {
		var row map[string]json.RawMessage
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		if string(row["msg"]) == `"`+controller.InventoryDispatchEvent+`"` && string(row["tenant"]) == `"export-peer"` {
			var timing struct {
				ClaimedAt time.Time `json:"claimed_at"`
				DueAt     time.Time `json:"due_at"`
			}
			if err := json.Unmarshal(scanner.Bytes(), &timing); err != nil || timing.DueAt.IsZero() || timing.ClaimedAt.IsZero() {
				t.Fatalf("低流量租户的领取缺少数据库时间戳: %v", err)
			}
			wait := timing.ClaimedAt.Sub(timing.DueAt)
			row["claimed_at"] = marshalReclaimReleaseJSON(t, claimedAt)
			row["due_at"] = marshalReclaimReleaseJSON(t, claimedAt.Add(-wait))
			moved++
		}
		if err := json.NewEncoder(&output).Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	if err := scanner.Err(); err != nil || moved != 1 {
		t.Fatalf("预期只改动一条低流量租户领取记录，实际 %d: %v", moved, err)
	}
	return output.Bytes()
}
