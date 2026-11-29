package cloudtest

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
)

func checkSignedCapacityDispatch(t *testing.T, server *httptest.Server, provider string, op operations.Operation,
	capacity capacityReleaseFixture, until time.Time,
) {
	t.Helper()
	cohort := func(tenant string, minimumClaims, maximumP95MS int) map[string]any {
		return map[string]any{"tenant": tenant, "provider": provider, "minimum_claims": minimumClaims, "maximum_p95_ms": maximumP95MS}
	}
	var log bytes.Buffer
	claim := func(tenant string, id int, claimed time.Time, wait time.Duration) {
		t.Helper()
		if err := json.NewEncoder(&log).Encode(map[string]any{"msg": "inventory_dispatch_claimed", "schema_version": 1,
			"tenant": tenant, "provider": provider, "account": "fixture-dispatch-account", "kind": "instance",
			"schedule_id": id, "fence": 1, "claimed_at": claimed, "due_at": claimed.Add(-wait), "due_wait_ms": wait.Milliseconds()}); err != nil {
			t.Fatal(err)
		}
	}
	claim("tenant", 1, capacity.From, 10*time.Millisecond)
	claim("tenant", 2, capacity.From.Add(time.Millisecond), 30*time.Millisecond)
	claim("tenant", 2, capacity.From.Add(time.Millisecond), 30*time.Millisecond)
	claim("quiet", 3, capacity.From.Add(2*time.Millisecond), 15*time.Millisecond)
	claim("other", 4, capacity.From.Add(2*time.Millisecond), time.Second)
	claim("quiet", 5, capacity.Until, time.Second)
	capacity.DispatchCohorts = []map[string]any{cohort("tenant", 2, 30), cohort("quiet", 1, 20)}
	capacity.DispatchLog = log.Bytes()
	args, signed := operationReleaseFixture(t, server.URL, provider, op, capacity.From, until, operationReleaseFixtureOptions{Capacity: &capacity})
	result := verifyCapacityRelease(t, server, args, signed, "")
	var report struct {
		Cohorts []struct {
			Observed commands.DispatchWaitStats `json:"observed"`
		} `json:"cohorts"`
		Passed bool `json:"passed"`
	}
	if err := json.Unmarshal(result, &report); err != nil || !report.Passed || len(report.Cohorts) != 2 ||
		report.Cohorts[0].Observed.Claims != 2 || report.Cohorts[0].Observed.P95 != 30 ||
		report.Cohorts[1].Observed.Claims != 1 || report.Cohorts[1].Observed.P95 != 15 || bytes.Contains(result, []byte("fixture-dispatch-account")) {
		t.Fatalf("dispatch summary did not match approved cohorts or leaked account data: %s, %v", result, err)
	}
	if err := os.WriteFile(filepath.Join(args[6], "dispatch.ndjson"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	verifyCapacityRelease(t, server, args, signed, "inventory_dispatch_archive_unverified")

	stricter := capacity
	stricter.DispatchCohorts = []map[string]any{cohort("tenant", 3, 20), cohort("quiet", 2, 20)}
	strictArgs, strictEvidence := operationReleaseFixture(t, server.URL, provider, op, capacity.From, until, operationReleaseFixtureOptions{Capacity: &stricter})
	result = verifyCapacityRelease(t, server, strictArgs, strictEvidence, "capacity_dispatch_failed")
	if !bytes.Contains(result, []byte("minimum_claims_not_met")) || !bytes.Contains(result, []byte("maximum_p95_exceeded")) {
		t.Fatalf("stricter policy did not report both failures: %s", result)
	}
	incomplete := capacity
	incomplete.DispatchCohorts = []map[string]any{cohort("quiet", 1, 20)}
	badArgs, badEvidence := operationReleaseFixture(t, server.URL, provider, op, capacity.From, until, operationReleaseFixtureOptions{Capacity: &incomplete})
	verifyCapacityRelease(t, server, badArgs, badEvidence, "inventory_dispatch_scope_mismatch")

	missing := capacity
	missing.DispatchLog = nil
	missingArgs, missingEvidence := operationReleaseFixture(t, server.URL, provider, op, capacity.From, until, operationReleaseFixtureOptions{Capacity: &missing})
	var output bytes.Buffer
	err := commands.RunOperationsClient(t.Context(), missingArgs, server.URL, pitrServiceToken,
		bytes.NewReader(missingEvidence), &output, server.Client().Transport)
	if err == nil || !strings.Contains(err.Error(), "does not match the approved policy") || output.Len() != 0 {
		t.Fatalf("missing signed dispatch log was not rejected: %v %s", err, &output)
	}
}

func checkSignedCapacityDispatchScopes(t *testing.T, server *httptest.Server, provider string, op operations.Operation,
	capacity capacityReleaseFixture, until time.Time, dispatch []byte,
) {
	t.Helper()
	var outside bytes.Buffer
	var approvedLine []byte
	var allowedClaims, unrelatedClaims int
	for line := range bytes.SplitSeq(bytes.TrimSpace(dispatch), []byte{'\n'}) {
		var claim struct {
			Account  string    `json:"account"`
			Region   string    `json:"region"`
			Kind     string    `json:"kind"`
			Provider string    `json:"provider"`
			Claimed  time.Time `json:"claimed_at"`
		}
		if err := json.Unmarshal(line, &claim); err != nil || claim.Region != op.Region || claim.Provider != provider ||
			claim.Kind != "instance" || claim.Claimed.Before(capacity.From) || !claim.Claimed.Before(capacity.Until) {
			t.Fatalf("controller did not emit scoped dispatch in the load window: %+v %v", claim, err)
		}
		switch claim.Account {
		case op.Account:
			allowedClaims++
			approvedLine = line
		case unrelatedCapacityDispatchAccount:
			unrelatedClaims++
			outside.Write(line)
			outside.WriteByte('\n')
		default:
			t.Fatalf("unexpected dispatch account %q", claim.Account)
		}
	}
	if allowedClaims != 1 || unrelatedClaims != 1 {
		t.Fatalf("wanted one claim for each project, got approved=%d unrelated=%d", allowedClaims, unrelatedClaims)
	}
	capacity.DispatchCohorts = []map[string]any{{"tenant": "tenant", "provider": provider, "minimum_claims": 1, "maximum_p95_ms": 3000}}
	capacity.RequireDispatchScopeCoverage = true
	verify := func(log []byte, issue string, covered int) {
		t.Helper()
		capacity.DispatchLog = log
		args, signed := operationReleaseFixture(t, server.URL, provider, op, capacity.From, until, operationReleaseFixtureOptions{Capacity: &capacity})
		raw := verifyCapacityRelease(t, server, args, signed, issue)
		var report struct {
			Cohorts []struct {
				Observed commands.DispatchWaitStats `json:"observed"`
				Coverage struct {
					Expected int                           `json:"expected"`
					Covered  int                           `json:"covered"`
					Missing  []inventory.FreshnessScopeKey `json:"missing"`
				} `json:"scope_coverage"`
			} `json:"cohorts"`
		}
		if err := json.Unmarshal(raw, &report); err != nil || len(report.Cohorts) != 1 || bytes.Contains(raw, []byte(unrelatedCapacityDispatchAccount)) {
			t.Fatalf("invalid scoped dispatch report: %s %v", raw, err)
		}
		group := report.Cohorts[0]
		if group.Observed.Claims != covered || group.Coverage.Expected != 1 || group.Coverage.Covered != covered || len(group.Coverage.Missing) != 1-covered {
			t.Fatalf("nonapproved schedule contributed to release evidence: %s", raw)
		}
	}
	verify(dispatch, "", 1)
	verify(outside.Bytes(), "inventory_dispatch_scopes_missing", 0)
	checkSignedDispatchControllerRevision(t, server, provider, op, capacity, until, approvedLine, outside.Bytes())
	checkSignedDispatchScopeBinding(t, server, provider, op, capacity, until, approvedLine, outside.Bytes())
}

func checkSignedDispatchControllerRevision(t *testing.T, server *httptest.Server, provider string, op operations.Operation,
	capacity capacityReleaseFixture, until time.Time, approved, outside []byte,
) {
	t.Helper()
	capacity.RequireDispatchControllerRevision = true
	revision, oldRevision := strings.Repeat("a", 40), strings.Repeat("b", 40)
	claim := func(build string, replacement bool) []byte {
		t.Helper()
		var record map[string]json.RawMessage
		if err := json.Unmarshal(approved, &record); err != nil {
			t.Fatal(err)
		}
		delete(record, "controller_revision")
		if build != "" {
			record["controller_revision"] = json.RawMessage(strconv.Quote(build))
		}
		if replacement {
			record["fence"] = json.RawMessage("10000")
		}
		var line bytes.Buffer
		if err := json.NewEncoder(&line).Encode(record); err != nil {
			t.Fatal(err)
		}
		return line.Bytes()
	}
	valid := claim(revision, false)
	for _, tc := range []struct {
		name                 string
		log                  []byte
		issue                string
		verified, unverified int
	}{
		{name: "candidate", log: bytes.Join([][]byte{valid, outside}, nil), verified: 1},
		{name: "missing build", log: claim("", false), issue: "inventory_dispatch_controller_revision_unverified", unverified: 1},
		{name: "wrong build", log: claim(oldRevision, false), issue: "inventory_dispatch_controller_revision_unverified", unverified: 1},
		{name: "mixed builds", log: bytes.Join([][]byte{valid, claim(oldRevision, true)}, nil), issue: "inventory_dispatch_controller_revision_unverified", verified: 1, unverified: 1},
		{name: "ambiguous build", log: bytes.Replace(valid, []byte(`{"`), []byte(`{"CONTROLLER_REVISION":"`+oldRevision+`","`), 1), issue: "inventory_dispatch_log_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			capacity.DispatchLog = tc.log
			args, signed := operationReleaseFixture(t, server.URL, provider, op, capacity.From, until, operationReleaseFixtureOptions{Capacity: &capacity})
			raw := verifyCapacityRelease(t, server, args, signed, tc.issue)
			var report struct {
				Revision string `json:"controller_revision"`
				Cohorts  []struct {
					Observed   commands.DispatchWaitStats `json:"observed"`
					Unverified int                        `json:"unverified_controller_claims"`
				} `json:"cohorts"`
			}
			if err := json.Unmarshal(raw, &report); err != nil || report.Revision != revision {
				t.Fatalf("invalid dispatch controller revision report: %s %v", raw, err)
			}
			if tc.issue != "inventory_dispatch_log_invalid" && (len(report.Cohorts) != 1 ||
				report.Cohorts[0].Observed.Claims != tc.verified || report.Cohorts[0].Unverified != tc.unverified) {
				t.Fatalf("unexpected dispatch revision counts: %s", raw)
			}
		})
	}
}
