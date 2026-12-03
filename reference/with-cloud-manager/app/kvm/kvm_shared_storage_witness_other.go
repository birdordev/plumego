//go:build !linux

package kvmapp

import (
	"context"
	"errors"
	"io"

	"with-cloud-manager/internal/kvm"
)

func runKVMStorageWitnessOnMount(context.Context, string, kvmStorageWitnessProfile, kvm.StorageWitnessObservation, kvm.SharedStorageSource, io.Writer) error {
	return errors.New("KVM shared storage witness requires Linux")
}
