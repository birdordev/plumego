package kvmapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
)

const kvmBootEvidenceFlag = "--boot-evidence"

func readLocalKVMBootID(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := os.Open("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	return io.ReadAll(io.LimitReader(file, 38))
}

func (probe KVMProbe) bootEvidence(ctx context.Context, hostUUID string) (string, error) {
	raw, err := probe.ReadBootID(ctx)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	id := strings.TrimSpace(string(raw))
	if err != nil || !kvmMachineUUID.MatchString(id) || id == "00000000-0000-0000-0000-000000000000" {
		return "", errors.New("cannot establish local KVM boot evidence")
	}
	digest := sha256.Sum256([]byte(hostUUID + "\n" + id))
	return hex.EncodeToString(digest[:]), nil
}
