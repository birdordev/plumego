//go:build linux || darwin

package kvmapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"with-cloud-manager/internal/kvm"
)

func TestKVMStorageWitnessLockHandoff(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	data := []byte("durable NFS trial sentinel")
	profile := kvmStorageWitnessProfile{Trial: "trial-lock", Sample: data, Digest: kvmWitnessDigest(data), HoldSeconds: 30}
	host := func(id string) kvm.StorageWitnessObservation {
		return kvm.StorageWitnessObservation{Host: id, Witness: profile.Trial + ".lock"}
	}
	check := func(*os.File) error { return nil }
	contend := func(id string) {
		t.Helper()
		var output bytes.Buffer
		if err := runKVMStorageWitnessFile(t.Context(), root, "contend", profile, host(id), &output, check); err != nil {
			t.Fatal(err)
		}
		var event kvm.StorageWitnessObservation
		if err := json.Unmarshal(output.Bytes(), &event); err != nil || event.Outcome != "blocked" || event.Host != id {
			t.Fatalf("unexpected contention: %q, %v", output.String(), err)
		}
	}
	begin := func(action, id string) (func(), *json.Decoder) {
		t.Helper()
		ctx, stop := context.WithCancel(t.Context())
		reader, writer := io.Pipe()
		done := make(chan error, 1)
		go func() {
			err := runKVMStorageWitnessFile(ctx, root, action, profile, host(id), writer, check)
			err = errors.Join(err, writer.Close())
			done <- err
		}()
		var waited bool
		t.Cleanup(func() {
			stop()
			if err := reader.Close(); err != nil {
				t.Error(err)
			}
			if !waited {
				<-done
			}
		})
		decoder := json.NewDecoder(reader)
		release := func() {
			t.Helper()
			stop()
			assertKVMStorageWitnessEvent(t, decoder, id, "release", "released")
			waited = true
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		return release, decoder
	}
	releaseFirst, first := begin("prime", "host-a")
	assertKVMStorageWitnessEvent(t, first, "host-a", "acquire", "acquired")
	synced := assertKVMStorageWitnessEvent(t, first, "host-a", "checkpoint", "synced")
	if synced.Digest != profile.Digest {
		t.Fatalf("checkpoint digest %q", synced.Digest)
	}
	contend("host-b")
	if err := runKVMStorageWitnessFile(t.Context(), root, "prime", profile, host("host-b"), io.Discard, check); err == nil {
		t.Fatal("overwrote a previous trial")
	}
	releaseFirst()

	releaseSecond, second := begin("hold", "host-b")
	assertKVMStorageWitnessEvent(t, second, "host-b", "acquire", "acquired")
	contend("host-a")
	releaseSecond()

	var output bytes.Buffer
	if err := runKVMStorageWitnessFile(t.Context(), root, "read", profile, host("host-a"), &output, check); err != nil || !bytes.Equal(output.Bytes(), data) {
		t.Fatalf("durable readback = %q, %v", output.Bytes(), err)
	}
	output.Reset()
	if err := runKVMStorageWitnessFile(t.Context(), root, "contend", profile, host("host-a"), &output, check); err == nil {
		t.Fatal("reported a missing lock as blocked")
	}
	var unexpected kvm.StorageWitnessObservation
	if err := json.Unmarshal(output.Bytes(), &unexpected); err != nil || unexpected.Outcome != "acquired" {
		t.Fatalf("missing negative lock witness: %q, %v", output.Bytes(), err)
	}
}

func assertKVMStorageWitnessEvent(t *testing.T, decoder *json.Decoder, host, action, outcome string) kvm.StorageWitnessObservation {
	t.Helper()
	var event kvm.StorageWitnessObservation
	if err := decoder.Decode(&event); err != nil || event.At.IsZero() || event.Host != host || event.Action != action || event.Outcome != outcome {
		t.Fatalf("unexpected witness event: %+v, %v", event, err)
	}
	return event
}

func TestKVMStorageWitnessRejectsLinkedOrChangedSample(t *testing.T) {
	dir := t.TempDir()
	data := []byte("original fixture data")
	original := filepath.Join(dir, "unrelated")
	if err := os.WriteFile(original, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("unrelated", filepath.Join(dir, "symlink.lock")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(original, filepath.Join(dir, "hardlink.lock")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "changed.lock"), []byte("altered"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	}()
	for _, id := range []string{"symlink", "hardlink", "changed"} {
		t.Run(id, func(t *testing.T) {
			p := kvmStorageWitnessProfile{Trial: id, Digest: kvmWitnessDigest(data)}
			event := kvm.StorageWitnessObservation{Witness: id + ".lock"}
			if err := runKVMStorageWitnessFile(t.Context(), root, "read", p, event, io.Discard, func(*os.File) error { return nil }); err == nil {
				t.Fatal("read evidence from a linked or altered sample")
			}
		})
	}
}
