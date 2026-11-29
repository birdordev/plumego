package apitest

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceInventoryDispatchStats(t *testing.T) {
	start := time.Date(2026, 11, 28, 8, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	var logs bytes.Buffer
	logger := cloud.InventoryDispatchLogger(&logs)
	fixture := controller.DispatchObservation{Tenant: "busy", Account: "shared", Provider: provider.TencentCVM, Kind: "instance", ScheduleID: math.MaxInt64}
	for i := 20; i > 0; i-- {
		fixture.Fence = int64(i)
		fixture.ClaimedAt = start.Add(time.Duration(i-1) * time.Millisecond)
		fixture.DueAt = fixture.ClaimedAt.Add(-time.Duration(i) * time.Millisecond)
		logger(fixture)
	}
	// A second replica re-delivers the first observation of the window; even though the log time differs, it must still be counted only once.
	logger(fixture)
	fixture.ScheduleID--
	fixture.Tenant, fixture.Provider = "quiet", provider.AlibabaECS
	fixture.DueAt, fixture.ClaimedAt = start, start.Add(3*time.Millisecond)
	logger(fixture)
	fixture.ScheduleID--
	fixture.Provider = provider.HuaweiECS
	fixture.DueAt, fixture.ClaimedAt = start, start
	logger(fixture)
	fixture.Tenant, fixture.DueAt, fixture.ClaimedAt = "outside", end, end
	logger(fixture)
	fixture.DueAt, fixture.ClaimedAt = start.Add(-time.Nanosecond), start.Add(-time.Nanosecond)
	logger(fixture)
	logs.WriteString(`{"msg":"other","detail":"private log payload"}` + "\n")

	args := []string{"inventory-dispatch-stats", "--from", "2026-11-28T16:00:00+08:00", "--until", end.Format(time.RFC3339),
		"--max-p95-ms", "19", "--expect", "quiet/huawei-ecs", "--expect", "quiet/alibaba-ecs"}
	var out bytes.Buffer
	err := commands.RunGovernanceClient(t.Context(), args, "unused-address", "", bytes.NewReader(logs.Bytes()), &out, nil)
	if err != nil {
		t.Fatal(err)
	}
	var report commands.DispatchStatsReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	busy := commands.DispatchWaitStats{Claims: 20, P50: 10, P95: 19, Max: 20}
	quiet := commands.DispatchWaitStats{Claims: 2, P50: 0, P95: 3, Max: 3}
	if !report.ThresholdMet || report.Claims != 22 || report.Duplicates != 1 || !report.From.Equal(start) || !report.Until.Equal(end) ||
		report.InputDigest != fmt.Sprintf("%x", sha256.Sum256(logs.Bytes())) || len(report.Providers) != 3 || len(report.Tenants) != 2 ||
		report.Providers[provider.TencentCVM] != busy || report.Tenants["busy"] != busy || report.Tenants["quiet"] != quiet ||
		report.Providers[provider.HuaweiECS] != (commands.DispatchWaitStats{Claims: 1}) || len(report.Missing) != 0 || len(report.OverLimit) != 0 {
		t.Fatalf("unexpected dispatch statistics: %s", &out)
	}
	if out.Len() == 0 || strings.Contains(out.String(), "private log payload") || strings.Contains(out.String(), `"account"`) || strings.Contains(out.String(), "schedule_id") {
		t.Fatalf("report exposed raw log details: %s", &out)
	}
	want := []commands.DispatchCohortStats{
		{DispatchCohort: commands.DispatchCohort{Tenant: "busy", Provider: provider.TencentCVM}, DispatchWaitStats: busy},
		{DispatchCohort: commands.DispatchCohort{Tenant: "quiet", Provider: provider.AlibabaECS}, DispatchWaitStats: commands.DispatchWaitStats{Claims: 1, P50: 3, P95: 3, Max: 3}},
		{DispatchCohort: commands.DispatchCohort{Tenant: "quiet", Provider: provider.HuaweiECS}, DispatchWaitStats: commands.DispatchWaitStats{Claims: 1}},
	}
	if !slices.Equal(report.Cohorts, want) {
		t.Fatalf("unexpected cohort order or values: %+v", report.Cohorts)
	}
	out.Reset()
	args[6] = "18"
	args = append(args, "--expect", "missing/tencent-cvm")
	err = commands.RunGovernanceClient(t.Context(), args, "", "", bytes.NewReader(logs.Bytes()), &out, nil)
	if err == nil || json.Unmarshal(out.Bytes(), &report) != nil || report.ThresholdMet ||
		!slices.Equal(report.Missing, []commands.DispatchCohort{{Tenant: "missing", Provider: provider.TencentCVM}}) ||
		!slices.Equal(report.OverLimit, []commands.DispatchCohort{{Tenant: "busy", Provider: provider.TencentCVM}}) ||
		len(report.Cohorts) != 4 || report.Cohorts[1].Claims != 0 {
		t.Fatalf("did not report missing and slow cohorts: %s, %v", &out, err)
	}
}

func TestInventoryDispatchStatsRejectsInvalidEvidence(t *testing.T) {
	var log bytes.Buffer
	at := time.Date(2026, 11, 28, 8, 0, 0, 0, time.UTC)
	cloud.InventoryDispatchLogger(&log)(controller.DispatchObservation{
		Tenant: "lab", Account: "account", Provider: provider.TencentCVM, Kind: "instance",
		ScheduleID: 3, Fence: 7, DueAt: at.Add(-time.Millisecond), ClaimedAt: at,
	})
	valid := log.String()
	args := []string{"--from", at.Format(time.RFC3339), "--until", at.Add(time.Minute).Format(time.RFC3339)}
	for name, input := range map[string]string{
		"future schema": strings.Replace(valid, `"schema_version":1`, `"schema_version":2`, 1),
		"missing wait":  strings.Replace(valid, `"due_wait_ms":1,`, "", 1),
		"forged wait":   strings.Replace(valid, `"due_wait_ms":1`, `"due_wait_ms":0`, 1),
		"nonpositive":   strings.Replace(valid, `"fence":7`, `"fence":0`, 1),
		"conflict":      valid + strings.Replace(valid, `"account":"account"`, `"account":"other"`, 1),
		"truncated":     valid + `{"msg":"inventory_dispatch_claimed"`,
		"oversized":     valid + strings.Repeat("x", 1<<16),
	} {
		t.Run(name, func(t *testing.T) {
			var report bytes.Buffer
			if err := commands.RunDispatchStats(t.Context(), args, strings.NewReader(input), &report); err == nil || report.Len() != 0 {
				t.Fatalf("invalid evidence produced report: %s, %v", &report, err)
			}
		})
	}

	var out bytes.Buffer
	err := commands.RunDispatchStats(t.Context(), args, strings.NewReader(`{"msg":"other"}`), &out)
	var empty commands.DispatchStatsReport
	if err == nil || json.Unmarshal(out.Bytes(), &empty) != nil || empty.ThresholdMet || empty.Claims != 0 {
		t.Fatalf("empty evidence was not reported as failing: %s, %v", &out, err)
	}
	for _, invalid := range [][]string{
		{"--from", "not-a-date", "--until", args[3]},
		{"--from", args[3], "--until", args[1]},
		append(slices.Clone(args), "--expect", "tenant/one/provider"),
		append(slices.Clone(args), "--expect", "tenant/provider", "--expect", "tenant/provider"),
		append(slices.Clone(args), "--max-p95-ms", "-2"),
	} {
		out.Reset()
		if err := commands.RunDispatchStats(t.Context(), invalid, strings.NewReader(valid), &out); err == nil || out.Len() != 0 {
			t.Fatalf("accepted invalid arguments %v: %s, %v", invalid, &out, err)
		}
	}
}

func TestAcceptanceWorkloadWatchDispatchStats(t *testing.T) {
	var logs bytes.Buffer
	at := time.Date(2026, 11, 28, 8, 0, 1, 0, time.UTC)
	logger := cloud.InventoryDispatchLogger(&logs)
	observation := controller.DispatchObservation{Tenant: "lab", Account: "shared", Provider: provider.TencentCVM,
		Kind: "instance", ScheduleID: 1, Fence: 1, DueAt: at.Add(-5 * time.Millisecond), ClaimedAt: at}
	logger(observation)
	observation.Kind, observation.ScheduleID, observation.DueAt = controller.WorkloadWatchScheduleKind, 2, at.Add(-250*time.Millisecond)
	logger(observation)
	observation.ScheduleID, observation.DueAt = 3, at.Add(-9*time.Millisecond)
	logger(observation)
	logger(observation)
	args := []string{"--from", at.Add(-time.Second).Format(time.RFC3339), "--until", at.Add(time.Minute).Format(time.RFC3339),
		"--max-p95-ms", "10", "--expect", "lab/tencent-cvm"}
	for _, tc := range []struct {
		name, schedule  string
		watch, passed   bool
		claims, copies  int
		scheduleID, p95 int64
	}{
		{name: "regular evidence excludes watch records", passed: true, claims: 1, p95: 5},
		{name: "watch evidence excludes regular records", watch: true, claims: 2, copies: 1, p95: 250},
		{name: "healthy sibling meets its own threshold", watch: true, schedule: "3", passed: true, claims: 1, copies: 1, scheduleID: 3, p95: 9},
		{name: "missing selected schedule fails", watch: true, schedule: "4", scheduleID: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags := slices.Clone(args)
			if tc.watch {
				flags = append(flags, "--workload-watch")
			}
			if tc.schedule != "" {
				flags = append(flags, "--schedule-id", tc.schedule)
			}
			var output bytes.Buffer
			err := commands.RunDispatchStats(t.Context(), flags, bytes.NewReader(logs.Bytes()), &output)
			var report commands.DispatchStatsReport
			if parseErr := json.Unmarshal(output.Bytes(), &report); parseErr != nil || (err == nil) != tc.passed ||
				report.ThresholdMet != tc.passed || report.WorkloadWatch != tc.watch || report.ScheduleID != tc.scheduleID ||
				report.Claims != tc.claims || report.Duplicates != tc.copies || report.Providers[provider.TencentCVM].P95 != tc.p95 {
				t.Fatalf("unexpected dispatch evidence: %s %v %v", output.String(), parseErr, err)
			}
		})
	}
	var output bytes.Buffer
	for _, flags := range [][]string{
		append(slices.Clone(args), "--schedule-id", "3"),
		append(slices.Clone(args), "--workload-watch", "--schedule-id", "0"),
	} {
		if err := commands.RunDispatchStats(t.Context(), flags, bytes.NewReader(logs.Bytes()), &output); err == nil || output.Len() != 0 {
			t.Fatalf("invalid schedule scope accepted: %s %v", output.String(), err)
		}
	}
	mislabeled := strings.Replace(logs.String(), controller.WorkloadWatchDispatchEvent, controller.InventoryDispatchEvent, 1)
	if err := commands.RunDispatchStats(t.Context(), args, strings.NewReader(mislabeled), &output); err == nil || output.Len() != 0 {
		t.Fatalf("watch event was accepted as ordinary evidence: %s %v", output.String(), err)
	}
}

func TestAcceptanceWorkloadWatchRoundEvidence(t *testing.T) {
	from := time.Date(2026, 11, 28, 8, 0, 0, 0, time.UTC)
	until := from.Add(time.Minute)
	claimed := from.Add(time.Second)
	finished := from.Add(2 * time.Second)
	var log bytes.Buffer
	cloud.InventoryDispatchLogger(&log)(controller.DispatchObservation{
		Tenant: "lab", Account: "shared", Provider: provider.TencentCVM, Kind: controller.WorkloadWatchScheduleKind,
		ScheduleID: 9, Fence: 2, DueAt: from, ClaimedAt: claimed,
	})
	claim := log.String()
	round := func(account string, fence int, at, committedBy time.Time) string {
		return fmt.Sprintf(`{"msg":%q,"schema_version":1,"tenant":"lab","account":%q,"provider":"tencent-cvm","schedule_id":9,"fence":%d,"finished_at":%q,"committed_by":%q}`+"\n",
			controller.WorkloadWatchRoundEvent, account, fence, at.Format(time.RFC3339Nano), committedBy.Format(time.RFC3339Nano))
	}
	valid := round("shared", 2, finished, finished.Add(time.Millisecond))
	flags := []string{"--from", from.Format(time.RFC3339), "--until", until.Format(time.RFC3339),
		"--workload-watch", "--schedule-id", "9", "--min-successful-rounds", "1", "--expect", "lab/tencent-cvm"}
	for _, tc := range []struct {
		name, logs string
		rounds     int
		invalid    bool
	}{
		{name: "reordered and duplicated", logs: valid + claim + valid, rounds: 1},
		{name: "claim only", logs: claim},
		{name: "confirmation unavailable", logs: claim + fmt.Sprintf(`{"msg":%q}`+"\n", controller.WorkloadWatchRoundUnconfirmedEvent)},
		{name: "commit observed after window", logs: claim + round("shared", 2, finished, until)},
		{name: "different lease fence", logs: claim + round("shared", 3, finished, finished)},
		{name: "different account", logs: claim + round("foreign", 2, finished, finished), invalid: true},
		{name: "finished before claim", logs: claim + round("shared", 2, from, finished), invalid: true},
		{name: "confirmation before finish", logs: claim + round("shared", 2, finished, claimed), invalid: true},
		{name: "conflicting results", logs: claim + valid + round("shared", 2, finished, finished), invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			err := commands.RunDispatchStats(t.Context(), flags, strings.NewReader(tc.logs), &output)
			if tc.invalid {
				if err == nil || output.Len() != 0 {
					t.Fatalf("invalid committed round produced evidence: %s %v", output.String(), err)
				}
				return
			}
			passed := tc.rounds >= 1
			var report commands.DispatchStatsReport
			if parseErr := json.Unmarshal(output.Bytes(), &report); parseErr != nil ||
				(err == nil) != passed || report.ThresholdMet != passed || report.Claims != 1 ||
				report.SuccessfulRounds == nil || *report.SuccessfulRounds != tc.rounds || report.MinSuccessfulRounds != 1 {
				t.Fatalf("unexpected round evidence: %s %v %v", output.String(), parseErr, err)
			}
		})
	}
}
