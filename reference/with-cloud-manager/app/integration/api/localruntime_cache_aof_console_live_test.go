package apitest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

func TestLiveCacheAOFConsoleWorkflow(t *testing.T) {
	for _, tc := range []struct {
		name, env string
	}{
		{"redis-cluster", "PLUMEGO_REDIS_AOF_CONSOLE"},
		{"valkey-cluster", "PLUMEGO_VALKEY_AOF_CONSOLE"},
		{"standalone", "PLUMEGO_STANDALONE_AOF_CONSOLE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := os.Getenv(tc.env)
			if path == "" {
				t.Skip("set an enrolled, disposable cache AOF recovery profile")
			}
			if os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL") == "" {
				t.Fatal("isolated PostgreSQL is required")
			}
			verifyLiveCacheAOFConsole(t, path)
		})
	}
}

func verifyLiveCacheAOFConsole(t *testing.T, profile string) {
	t.Helper()
	const (
		id        = "00000000-0000-4000-8000-000000000096"
		corruptID = "00000000-0000-4000-8000-000000000097"
		segment   = editConnector + "/cache-aof"
		item      = segment + "-preflights/" + id
		operation = editConnector + "/operations/" + id
	)
	var private delivery.CacheAOFApprovalProfile
	if err := delivery.DecodeFile(profile, &private); err != nil {
		t.Fatal(err)
	}
	verifyCacheAOFEnrollmentAtWrite(t, profile)
	target, err := delivery.DescribeCacheAOFRecovery(profile)
	if err != nil || target == nil {
		t.Fatalf("enrolled profile: %v", err)
	}
	db, server, lostReceipt, client := startRecoveryConsoleAPI(t, operation+"/receipt")
	send := client.call
	send(http.MethodPost, strings.TrimSuffix(editConnector, "/site"), "admin",
		localruntime.Registration{ID: "site", Agent: "agent"}, http.StatusCreated, nil)
	watchLocalRuntimeFixture(t, server, makeRecoveryAgentConfig(t, "cache_aof_restore_profiles", profile, client.token), recoveryAgentOutput{t})
	key := target.ConsoleKey()
	awaitLiveConnectorWorkflow(t, "cache AOF recovery catalog", func() bool {
		var catalog map[string]delivery.CacheAOFRecoveryTarget
		send(http.MethodGet, segment+"-targets", "admin", nil, http.StatusOK, &catalog)
		return catalog[key] == *target
	})

	request := map[string]string{"id": id, "profile": key, "generation": target.Generation}
	send(http.MethodPost, segment+"-preflights", "viewer", request, http.StatusForbidden, nil)
	verifyCorruptRecoveryPreflight(t, send, request, corruptID, segment, cacheAOFIncrement(t, private.Shards[len(private.Shards)-1]))
	send(http.MethodPost, segment+"-preflights", "admin", request, http.StatusCreated, nil)
	var preview localruntime.ConnectorPreflightState
	awaitLiveConnectorWorkflow(t, "cache AOF preflight", func() bool {
		send(http.MethodGet, item, "admin", nil, http.StatusOK, &preview)
		if preview.Status == "unavailable" || preview.Status == "ineligible" {
			t.Fatalf("cache AOF preflight ended as %s", preview.Status)
		}
		return preview.Status == "ready" && preview.Plan != nil
	})
	var approved delivery.CacheAOFApproval
	if err := json.Unmarshal([]byte(preview.Plan.Manifest), &approved); err != nil {
		t.Fatal(err)
	}
	if preview.Plan.Kind != "site-cache-aof-restore" || !approved.Valid() || approved.ConsoleTarget() != *target {
		t.Fatal("AOF plan lost its enrolled destination or recovery point")
	}
	list := editConnector + "/operations"
	send(http.MethodPost, list, "admin", localruntime.OperationInput{ID: id, Plan: *preview.Plan}, http.StatusBadRequest, nil)
	send(http.MethodPost, item+"/submit", "admin", map[string]string{"sha256": strings.Repeat("f", 64)}, http.StatusConflict, nil)
	send(http.MethodPost, item+"/submit", "admin", map[string]string{"sha256": preview.Plan.SHA256}, http.StatusCreated, nil)
	for i := range private.Shards {
		if found := cacheAOFDocker(t, private, "container", "ls", "-aq", "--filter", "name=^/"+cacheAOFContainerName(private, i)+"$"); found != "" {
			t.Fatal("recovery created a container before independent approval")
		}
	}
	review := localruntime.OperationReview{SHA256: preview.Plan.SHA256, Action: "approve"}
	send(http.MethodPut, operation+"/review", "admin", review, http.StatusForbidden, nil)
	send(http.MethodPut, operation+"/review", "reviewer", review, http.StatusOK, nil)
	awaitLiveConnectorWorkflow(t, "cache AOF execution receipt", func() bool {
		var op localruntime.Operation
		send(http.MethodGet, operation, "admin", nil, http.StatusOK, &op)
		if op.Status == "failed" || op.Status == "uncertain" || op.Status == "rejected" {
			t.Fatalf("cache AOF recovery ended as %s: %+v", op.Status, op.Receipt)
		}
		return lostReceipt.Load()
	})
	before := cacheAOFDestinationIdentities(t, private)
	restoreEnrollment := disableCacheAOFConsole(t, profile)
	defer restoreEnrollment()
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_local_operations SET claim_until=clock_timestamp()-interval '1 second'
		WHERE tenant_id='tenant' AND project_id='project' AND connector_id='site' AND operation_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	var restored localruntime.Operation
	awaitLiveConnectorWorkflow(t, "cache AOF read-only receipt reconciliation", func() bool {
		send(http.MethodGet, operation, "admin", nil, http.StatusOK, &restored)
		return restored.Status == "succeeded"
	})
	var disk delivery.CacheAOFRestoreEvidence
	if err := delivery.DecodeFile(filepath.Join(private.ReportDirectory, "aof-"+id+"-"+preview.Plan.SHA256[:12]+".json"), &disk); err != nil {
		t.Fatal(err)
	}
	wantSlots := 0
	if private.NetworkID != "" {
		wantSlots = 16384
	}
	if restored.Approver == restored.Requester || restored.WriteAuthorizedAt == nil || restored.Plan != *preview.Plan ||
		restored.Receipt == nil || restored.Receipt.CacheAOFRestore == nil || *restored.Receipt.CacheAOFRestore != disk ||
		!disk.ObjectivesMet || disk.VerifiedShards != len(private.Shards) || disk.VerifiedSlots != wantSlots {
		t.Fatalf("unexpected reconciled AOF evidence: %+v", restored.Receipt)
	}
	assertRecoveryLedgerMeasurement(t, func(path string, out any) { send(http.MethodGet, path, "viewer", nil, http.StatusOK, out) }, restored.Plan.Kind, id, restored.Status, disk.ObservedRPOMS, disk.ObservedRTOMS, disk.ReadBackAt, disk.ObjectivesMet)
	t.Logf("reconciled %d shards, %d slots, RPO %d ms, RTO %d ms", disk.VerifiedShards, disk.VerifiedSlots, disk.ObservedRPOMS, disk.ObservedRTOMS)
	if !slices.Equal(before, cacheAOFDestinationIdentities(t, private)) {
		t.Fatal("read-only reconciliation replaced or restarted a recovery container")
	}
	for i, shard := range private.Shards {
		for _, witness := range private.Checks[shard.Name].Witnesses {
			sum := cacheAOFDocker(t, private, "exec", cacheAOFContainerName(private, i), private.Engine+"-cli",
				"--raw", "EVAL", "return redis.sha1hex(redis.call('DUMP',KEYS[1]))", "1", witness.Key)
			if sum != witness.DumpSHA1 {
				t.Fatalf("shard %s did not recover its business data", shard.Name)
			}
		}
	}
}

func verifyCacheAOFEnrollmentAtWrite(t *testing.T, file string) {
	t.Helper()
	plan, err := localruntime.PlanCacheAOFRestore(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	var approval delivery.CacheAOFApproval
	if err := json.Unmarshal([]byte(plan.Manifest), &approval); err != nil {
		t.Fatal(err)
	}
	calls := 0
	var restore func()
	defer func() {
		if restore != nil {
			restore()
		}
	}()
	_, dispatched, err := delivery.ExecuteCacheAOFRestore(t.Context(), file, "revoked-enrollment", plan.SHA256, approval, true,
		func(context.Context) error {
			calls++
			restore = disableCacheAOFConsole(t, file)
			return nil
		})
	if err == nil || dispatched || calls != 1 || !strings.Contains(err.Error(), "cache AOF recovery enrollment changed") {
		t.Fatalf("write after enrollment changed: calls=%d dispatched=%t err=%v", calls, dispatched, err)
	}
}

func disableCacheAOFConsole(t *testing.T, file string) func() {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var profile delivery.CacheAOFApprovalProfile
	if err := json.Unmarshal(raw, &profile); err != nil {
		t.Fatal(err)
	}
	profile.ConsoleRecovery = false
	replacement, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	replaceCacheAOFProfile(t, file, replacement)
	return func() { replaceCacheAOFProfile(t, file, raw) }
}

func replaceCacheAOFProfile(t *testing.T, file string, content []byte) {
	t.Helper()
	stage := file + ".fixture-next"
	if err := os.WriteFile(stage, content, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(stage, file); err != nil {
		t.Fatal(err)
	}
}

func cacheAOFIncrement(t *testing.T, shard delivery.CacheAOFShard) string {
	t.Helper()
	for part := range shard.Files {
		if !strings.HasSuffix(part, ".incr.aof") {
			continue
		}
		path := filepath.Join(shard.Directory, part)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() > 0 {
			return path
		}
	}
	t.Fatal("AOF test fixture needs a nonempty incremental part on the last shard")
	return ""
}

func cacheAOFContainerName(p delivery.CacheAOFApprovalProfile, i int) string {
	return fmt.Sprintf("%s-aof-%02d", p.Name, i+1)
}

func cacheAOFDestinationIdentities(t *testing.T, p delivery.CacheAOFApprovalProfile) []string {
	t.Helper()
	ids := make([]string, len(p.Shards))
	for i := range ids {
		ids[i] = cacheAOFDocker(t, p, "container", "inspect", "--format", "{{.Id}} {{.State.StartedAt}}", cacheAOFContainerName(p, i))
	}
	return ids
}

func cacheAOFDocker(t *testing.T, profile delivery.CacheAOFApprovalProfile, args ...string) string {
	t.Helper()
	command := exec.CommandContext(t.Context(), profile.DockerBinary, append([]string{"--host", "unix://" + profile.EngineSocket}, args...)...)
	output, err := command.Output()
	if err != nil {
		t.Fatalf("inspect disposable cache recovery fixture: %v", err)
	}
	return strings.TrimSpace(string(output))
}
