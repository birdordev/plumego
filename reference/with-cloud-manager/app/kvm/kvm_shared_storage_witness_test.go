package kvmapp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
)

func TestKVMStorageWitnessPlanChecksScopeAndAction(t *testing.T) {
	base, err := url.Parse("https://cloud-manager.example.net")
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"shared-storage-witness", "lab", "compute", "site-a", "host-a", "2", "contend"}
	plan, err := PlanKVMRequest(base, args)
	if err != nil || plan.Method != http.MethodGet || plan.Target.String() != "https://cloud-manager.example.net/v1/tenants/lab/projects/compute/kvm/sites/site-a/hosts/host-a" {
		t.Fatalf("unexpected witness plan: %+v, %v", plan, err)
	}
	for _, wrong := range []struct {
		index int
		value string
	}{{4, "../other"}, {5, "0"}, {5, "02"}, {6, "delete"}} {
		malformed := append([]string(nil), args...)
		malformed[wrong.index] = wrong.value
		if _, err := PlanKVMRequest(base, malformed); err == nil {
			t.Fatalf("accepted malformed witness target: %v", malformed)
		}
	}
}

func TestKVMStorageWitnessProfilePinsSampleAndWindow(t *testing.T) {
	data := []byte("approved witness data")
	profile := kvmStorageWitnessProfile{Trial: "trial-1", UUID: "feaa8a19-4765-4bb4-a383-3a1011ba0001",
		Pool: "shared-nfs", Mount: "/mnt/nfs", Digest: kvmWitnessDigest(data), Sample: data, HoldSeconds: 30}
	encode := func(p kvmStorageWitnessProfile) *bytes.Reader {
		t.Helper()
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		return bytes.NewReader(raw)
	}
	if _, err := readKVMStorageWitnessProfile(encode(profile), "prime"); err != nil {
		t.Fatal(err)
	}
	if _, err := readKVMStorageWitnessProfile(encode(profile), "hold"); err == nil {
		t.Fatal("read-write probe accepted inline sample unexpectedly")
	}
	profile.Sample = []byte("changed")
	if _, err := readKVMStorageWitnessProfile(encode(profile), "prime"); err == nil {
		t.Fatal("accepted a changed checkpoint")
	}
	profile.Sample, profile.HoldSeconds = nil, 0
	if _, err := readKVMStorageWitnessProfile(encode(profile), "read"); err != nil {
		t.Fatal(err)
	}
	profile.Mount = "/mnt/../nfs"
	if _, err := readKVMStorageWitnessProfile(encode(profile), "read"); err == nil {
		t.Fatal("accepted an ambiguous mount directory")
	}
}
