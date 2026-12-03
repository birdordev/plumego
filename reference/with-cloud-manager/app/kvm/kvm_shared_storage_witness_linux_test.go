package kvmapp

import (
	"errors"
	"io"
	"os"
	"testing"

	"with-cloud-manager/internal/kvm"
)

func TestKVMStorageWitnessRejectsLocalFilesystem(t *testing.T) {
	dir := t.TempDir()
	profile := kvmStorageWitnessProfile{Trial: "witness-guard", Mount: dir, Sample: []byte("sample"), HoldSeconds: 1}
	event := kvm.StorageWitnessObservation{Host: "host-a", Witness: profile.Trial + ".lock"}
	source := kvm.SharedStorageSource{Server: "10.24.0.9", Export: "/kvm/compute"}
	err := runKVMStorageWitnessOnMount(t.Context(), "prime", profile, event, source, io.Discard)
	if !errors.Is(err, ErrKVMUnsafeTarget) {
		t.Fatalf("expected local filesystem to be rejected, got %v", err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatalf("rejected mount was modified: %v, %v", files, err)
	}
}
