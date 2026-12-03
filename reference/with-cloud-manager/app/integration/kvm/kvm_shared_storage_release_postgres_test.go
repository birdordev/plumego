//go:build linux || darwin

package kvmtest

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/kvm"
)

const fixtureSharedReleaseTrial = "nfs-recovery-01"

func TestAcceptanceKVMSharedStorageRelease(t *testing.T) {
	db, first, second := prepareKVM(t)
	a := newHostFenceArchive(t, db)
	pool := fixtureSharedStorage
	registerSharedStorageFixture(t, first, pool)
	one, two := fixtureKVMHost(), fixtureKVMHost()
	one.SharedStoragePool, two.SharedStoragePool = pool.ID, pool.ID
	two.ID, two.UUID, two.Agent, two.StoragePool = fixtureMigrationHost, fixtureMigrationUUID, "replacement-agent", "fallback-nfs"
	hosts := []kvm.HostSpec{one, two}
	tokens := []string{fixtureKVMAgent, fixtureKVMReplacement}
	approved := make([]map[string]any, len(hosts))
	trials := make([]map[string]any, len(hosts))
	for i, host := range hosts {
		expectKVM(t, kvmRequest(t, first, fixtureKVMAdmin, "POST", fixtureKVMSite+"/hosts", "", "", host), 201, nil)
		approved[i] = map[string]any{"host": host.ID, "host_uuid": host.UUID, "generation": 1,
			"local_pool": host.StoragePool, "mount": "/mnt/" + host.StoragePool}
		trials[i] = map[string]any{"host": host.ID, "withdrawal": "reported_zero"}
	}
	sample := func(i int, sequence int64, healthy bool, label string) {
		t.Helper()
		host := hosts[i]
		report := kvm.Report{UUID: host.UUID, Generation: 1, Sequence: sequence}
		if healthy {
			report.Capacity = fixtureKVMReport().Capacity
			report.SharedStorage = &kvm.SharedStorageEvidence{ID: pool.ID, SharedStorageSource: pool.SharedStorageSource}
		}
		path := fixtureKVMSite + "/hosts/" + host.ID
		expectKVM(t, kvmRequest(t, first, tokens[i], "PUT", path+"/capacity", "", "", report), 200, nil)
		var current kvm.Host
		expectKVM(t, kvmRequest(t, second, fixtureKVMOperator, "GET", path, "", "", nil), 200, &current)
		trials[i][label] = a.sharedStorageObservation(host.ID+"-"+label+".json", a.encode(current))
	}
	for i := range hosts {
		sample(i, 1, true, "before")
	}
	data := []byte("fixture exclusive fsync checkpoint")
	locks := []map[string]any{
		a.sharedStorageLock(one, "acquire", "acquired", 0),
		a.sharedStorageLock(two, "contend", "blocked", 1),
	}
	at := a.now()
	dataBefore := map[string]any{"at": at, "file": a.record("checkpoint.bin", data)}
	checkpoint := a.record("checkpoint.json", a.encode(sharedStorageWitnessEvent(one, at, "checkpoint", "synced", hostFenceDigest(data))))
	fault := a.now()
	probes := make([]kvm.PlacementInput, len(hosts))
	for i, host := range hosts {
		sample(i, 2, false, "unavailable")
		probe := sharedStoragePlacement(pool.ID, host.ID, 512)
		probe.StoragePool = host.StoragePool
		probes[i] = probe
		res := kvmRequest(t, second, fixtureKVMOperator, "POST", fixtureVMPlacementPath, "", "fault-"+host.ID, probe)
		expectKVM(t, res, 409, nil)
		trials[i]["rejected"] = a.sharedStorageObservation(host.ID+"-rejected.json", a.encode(map[string]any{
			"status": res.Code, "request": probe, "response": json.RawMessage(res.Body.Bytes()),
		}))
	}
	reconnected := a.now()
	locks = append(locks,
		a.sharedStorageLock(two, "contend", "blocked", 2),
		a.sharedStorageLock(one, "release", "released", 3),
		a.sharedStorageLock(two, "acquire", "acquired", 4),
		a.sharedStorageLock(one, "contend", "blocked", 5),
		a.sharedStorageLock(two, "release", "released", 6),
	)
	for i, host := range hosts {
		sample(i, 3, true, "recovered")
		mount := fmt.Sprintf("%d 25 0:41 / /mnt/%s rw,relatime - nfs4 %s:%s rw,vers=4.2,proto=tcp,addr=%s,local_lock=none\n",
			64+i, host.StoragePool, pool.Server, pool.Export, pool.Server)
		trials[i]["mountinfo"] = a.sharedStorageObservation(host.ID+"-mountinfo", []byte(mount))
		trials[i]["readback"] = a.sharedStorageObservation(host.ID+"-readback.bin", data)
		var recovered kvm.Placement
		expectKVM(t, kvmRequest(t, first, fixtureKVMOperator, "POST", fixtureVMPlacementPath, "", "recovered-"+host.ID, probes[i]), 201, &recovered)
		trials[i]["placement_id"], trials[i]["placement_at"] = recovered.ID, a.now()
		expectKVM(t, kvmRequest(t, second, fixtureKVMOperator, "DELETE", fixtureVMPlacementPath+"/"+recovered.ID, "", "", nil), 200, nil)
	}
	policy := map[string]any{
		"version": 1, "tenant": "lab", "project": "compute", "site": "site-a", "trial_id": fixtureSharedReleaseTrial,
		"from": a.from, "until": a.now(), "pool": pool, "hosts": approved, "data_sha256": hostFenceDigest(data),
		"witness_disk_mib": 512, "max_withdrawal_ms": 60_000, "max_recovery_ms": 60_000,
	}
	trace := map[string]any{
		"version": 1, "trial_id": fixtureSharedReleaseTrial, "fault_at": fault, "reconnected_at": reconnected,
		"fault_log": a.record("fault.log", []byte("site fixture outage and reconnect")), "data_before": dataBefore,
		"hosts": trials, "locks": locks, "witness_format": kvm.StorageWitnessFormat, "checkpoint_log": checkpoint,
	}
	verifySharedStorageReleaseFixture(t, a, second, policy, trace)
}

func (a *hostFenceArchive) sharedStorageObservation(name string, content []byte) map[string]any {
	a.t.Helper()
	return map[string]any{"at": a.now(), "file": a.record(name, content)}
}

func (a *hostFenceArchive) sharedStorageLock(host kvm.HostSpec, action, outcome string, step int) map[string]any {
	a.t.Helper()
	at := a.now()
	event := sharedStorageWitnessEvent(host, at, action, outcome, "")
	return map[string]any{"at": at, "file": a.record(fmt.Sprintf("lock-%d.json", step), a.encode(event)),
		"host": host.ID, "action": action, "outcome": outcome, "witness": event.Witness}
}

func sharedStorageWitnessEvent(host kvm.HostSpec, at time.Time, action, outcome, dataDigest string) kvm.StorageWitnessObservation {
	return kvm.StorageWitnessObservation{At: at, Host: host.ID, UUID: host.UUID, Generation: 1,
		Pool: host.SharedStoragePool, Trial: fixtureSharedReleaseTrial, Witness: fixtureSharedReleaseTrial + ".lock",
		Action: action, Outcome: outcome, Digest: dataDigest}
}

func verifySharedStorageReleaseFixture(t *testing.T, a *hostFenceArchive, handler http.Handler, policy, trace map[string]any) {
	t.Helper()
	build := strings.Repeat("d", 40)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set(models.BuildRevisionHeader, build)
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	policy["api_base"], policy["api_revision"], policy["reviewer_public_key"] = server.URL, build, hex.EncodeToString(public)
	rollback := a.record("rollback.log", []byte("site fixture removed the test file and both witness reservations"))
	var report bytes.Buffer
	verify := func(token string, p, document map[string]any) error {
		policyRaw := a.encode(p)
		body := a.encode(map[string]any{"version": 1, "policy_sha256": hostFenceDigest(policyRaw),
			"trace": a.record("trace.json", a.encode(document)), "rollback": rollback})
		args := []string{"verify-shared-storage-release", "lab", "compute", "--policy", a.write("policy.json", policyRaw),
			"--artifacts", a.dir, "--signature", a.write("evidence.sig", ed25519.Sign(private, body))}
		report.Reset()
		return commands.RunOperationsClient(t.Context(), args, server.URL, token, bytes.NewReader(body), &report, server.Client().Transport)
	}
	if err := verify(fixtureKVMOperator, policy, trace); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Pool  kvm.SharedStorage `json:"pool"`
		Hosts []struct {
			ID               string `json:"host"`
			PlacementID      string `json:"placement_id"`
			WithdrawalMillis int64  `json:"withdrawal_ms"`
		} `json:"hosts"`
	}
	if err := json.Unmarshal(report.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Pool.SharedStorageSpec != fixtureSharedStorage || len(result.Hosts) != 2 ||
		result.Hosts[0].ID != "host-one" || result.Hosts[1].ID != fixtureMigrationHost ||
		result.Hosts[0].PlacementID == result.Hosts[1].PlacementID || result.Hosts[0].WithdrawalMillis < 1 {
		t.Fatalf("unexpected shared storage verification result: %+v", result)
	}
	reject := func(name, token, diagnostic string, p, document map[string]any) {
		t.Run(name, func(t *testing.T) {
			err := verify(token, p, document)
			if err == nil || !strings.Contains(err.Error(), diagnostic) || report.Len() != 0 {
				t.Fatalf("expected %q, received %v and %q", diagnostic, err, report.String())
			}
		})
	}
	reject("tenant", fixtureKVMGuest, "HTTP 403", policy, trace)
	mixed := maps.Clone(policy)
	mixed["api_revision"] = strings.Repeat("a", 40)
	reject("mixed build", fixtureKVMOperator, "build revision", mixed, trace)
	wrongData := maps.Clone(policy)
	wrongData["data_sha256"] = strings.Repeat("a", 64)
	reject("different checkpoint", fixtureKVMOperator, "durable checkpoint", wrongData, trace)
	brokenLock := maps.Clone(trace)
	brokenSteps := slices.Clone(trace["locks"].([]map[string]any))
	brokenSteps[2] = maps.Clone(brokenSteps[2])
	brokenSteps[2]["outcome"] = "acquired"
	brokenLock["locks"] = brokenSteps
	reject("lock lost after reconnect", fixtureKVMOperator, "cross-host exclusion", policy, brokenLock)
	missingCheckpoint := maps.Clone(trace)
	delete(missingCheckpoint, "checkpoint_log")
	reject("missing probe sync record", fixtureKVMOperator, "cross-host exclusion", policy, missingCheckpoint)
	incorrectRaw := maps.Clone(trace)
	steps := slices.Clone(trace["locks"].([]map[string]any))
	steps[2] = maps.Clone(steps[2])
	wrongWitness := sharedStorageWitnessEvent(kvm.HostSpec{ID: fixtureMigrationHost, UUID: fixtureKVMUUID,
		SharedStoragePool: fixtureSharedStorage.ID}, steps[2]["at"].(time.Time), "contend", "blocked", "")
	steps[2]["file"] = a.record("other-machine-lock.json", a.encode(wrongWitness))
	incorrectRaw["locks"] = steps
	reject("lock raw event from another machine", fixtureKVMOperator, "cross-host exclusion", policy, incorrectRaw)
	legacy := maps.Clone(trace)
	delete(legacy, "witness_format")
	delete(legacy, "checkpoint_log")
	if err := verify(fixtureKVMOperator, policy, legacy); err != nil {
		t.Fatalf("legacy archive was rejected: %v", err)
	}
	reused := maps.Clone(trace)
	reusedHosts := slices.Clone(trace["hosts"].([]map[string]any))
	reusedHosts[1] = maps.Clone(reusedHosts[1])
	reusedHosts[1]["placement_id"] = reusedHosts[0]["placement_id"]
	reused["hosts"] = reusedHosts
	reject("reused placement receipt", fixtureKVMOperator, "does not match the approved drill", policy, reused)
	checkSharedStorageDraftRoundtrip(t, a, server, policy, trace, private, rollback["path"])
	a.write("host-one-readback.bin", []byte("altered"))
	reject("tampered readback", fixtureKVMOperator, "does not match the approved export", policy, trace)
}
