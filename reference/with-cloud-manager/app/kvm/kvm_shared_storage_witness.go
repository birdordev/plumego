package kvmapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/kvm"
)

const maxKVMStorageWitnessData = 64 << 10

type kvmStorageWitnessProfile struct {
	Trial       string `json:"trial_id"`
	UUID        string `json:"host_uuid"`
	Pool        string `json:"shared_storage_pool_id"`
	Mount       string `json:"mount"`
	Digest      string `json:"data_sha256"`
	Sample      []byte `json:"sample,omitempty"`
	HoldSeconds int    `json:"hold_seconds,omitempty"`
}

func validKVMStorageWitnessAction(action string) bool {
	switch action {
	case "prime", "hold", "contend", "read", "mountinfo":
		return true
	default:
		return false
	}
}

func readKVMStorageWitnessProfile(input io.Reader, action string) (kvmStorageWitnessProfile, error) {
	var profile kvmStorageWitnessProfile
	raw, err := projecthttp.ReadInput(input, 128<<10)
	if err != nil {
		return profile, err
	}
	holding := action == "prime" || action == "hold"
	if !models.DecodeUniqueJSONObject(raw, &profile, true) || !validKVMStorageWitnessAction(action) ||
		!kvmUnitName.MatchString(profile.Trial) || !kvmUnitName.MatchString(profile.Pool) || !kvmMachineUUID.MatchString(profile.UUID) ||
		!filepath.IsAbs(profile.Mount) || filepath.Clean(profile.Mount) != profile.Mount || profile.Mount == "/" || len(profile.Mount) > 1024 ||
		len(profile.Digest) != sha256.Size*2 || strings.ToLower(profile.Digest) != profile.Digest ||
		(holding && (profile.HoldSeconds < 1 || profile.HoldSeconds > 3600)) || (!holding && profile.HoldSeconds != 0) {
		return profile, errors.New("invalid KVM shared storage witness profile")
	}
	if _, err := hex.DecodeString(profile.Digest); err != nil {
		return profile, errors.New("invalid KVM shared storage witness digest")
	}
	if action == "prime" {
		if len(profile.Sample) == 0 || len(profile.Sample) > maxKVMStorageWitnessData || kvmWitnessDigest(profile.Sample) != profile.Digest {
			return profile, errors.New("KVM witness sample does not match the approved digest")
		}
	} else if len(profile.Sample) != 0 {
		return profile, errors.New("KVM witness sample is only accepted when creating the probe")
	}
	return profile, nil
}

func runKVMSharedStorageWitness(ctx context.Context, api KVMVMAPI, id string, generation int64, action string,
	input io.Reader, output io.Writer) error {
	if runtime.GOOS != "linux" {
		return errors.New("KVM shared storage witness requires Linux")
	}
	profile, err := readKVMStorageWitnessProfile(input, action)
	if err != nil {
		return err
	}
	checkCtx, stop := context.WithTimeout(ctx, 25*time.Second)
	probe := KVMProbe{Read: runLocalVirsh}
	source, err := resolveKVMStorageWitnessMount(checkCtx, api, probe, id, generation, profile)
	stop()
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	event := kvm.StorageWitnessObservation{Host: id, UUID: profile.UUID, Generation: generation, Pool: profile.Pool,
		Trial: profile.Trial, Witness: profile.Trial + ".lock"}
	return runKVMStorageWitnessOnMount(ctx, action, profile, event, source, output)
}

func resolveKVMStorageWitnessMount(ctx context.Context, api KVMVMAPI, probe KVMProbe, id string, generation int64,
	profile kvmStorageWitnessProfile) (kvm.SharedStorageSource, error) {
	var empty kvm.SharedStorageSource
	host, err := readKVMObservationHost(ctx, api, id, generation)
	if err != nil {
		return empty, err
	}
	if host.UUID != profile.UUID || host.SharedStoragePool != profile.Pool || host.Draining {
		return empty, ErrKVMUnsafeTarget
	}
	caps, err := probe.Read(ctx, "capabilities")
	if err != nil {
		return empty, err
	}
	if _, err := readKVMMemory(caps, profile.UUID); err != nil {
		return empty, err
	}
	probe.shared, err = loadKVMSharedStorage(ctx, api, host)
	if err != nil {
		return empty, err
	}
	mount, err := probe.poolPath(ctx, host.StoragePool)
	if err != nil {
		return empty, err
	}
	if mount != profile.Mount {
		return empty, ErrKVMUnsafeTarget
	}
	if err := probe.verifyPersistentSharedPool(ctx, host.StoragePool, mount); err != nil {
		return empty, err
	}
	return probe.shared.SharedStorageSource, nil
}

func kvmWitnessDigest(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}
