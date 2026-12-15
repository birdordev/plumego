package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"time"
)

func unusedWholeDiskGeneration(ctx context.Context, number string) (generation string, retErr error) {
	root, err := os.OpenRoot("/sys/dev/block/" + number)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	_, partErr := root.Stat("partition")
	if blockAttribute(root, "dev") != number || blockAttribute(root, "ro") != "0" ||
		!errors.Is(partErr, os.ErrNotExist) {
		return "", ErrConflict
	}
	sequence := blockAttribute(root, "diskseq")
	seq, err := strconv.ParseUint(sequence, 10, 64)
	if err != nil || seq == 0 {
		return "", errors.Join(ErrConflict, err)
	}
	if err := errors.Join(requireNoBlockHolders(root, "holders"), requireNoBlockHolders(root, "slaves"),
		requireNoBlockConsumers(map[string]bool{number: true})); err != nil {
		return "", err
	}
	parts, partial := blockPartitions(ctx, root)
	if partial || len(parts) != 0 {
		return "", ErrConflict
	}
	return sequence, nil
}

func physicalDiskSignatures(ctx context.Context, device *os.File) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "/usr/sbin/wipefs", "--no-act", "--json", "--output", "TYPE", "/proc/self/fd/3")
	command.ExtraFiles = []*os.File{device}
	command.Env = []string{"LC_ALL=C"}
	output := limitedOutput{left: 16 << 10}
	command.Stdout = &output
	if err := command.Run(); err != nil {
		return nil, errors.Join(err, ctx.Err())
	}
	var result struct {
		Signatures []struct {
			Type string `json:"type"`
		} `json:"signatures"`
	}
	decoder := json.NewDecoder(&output.Buffer)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) || result.Signatures == nil {
		return nil, ErrConflict
	}
	types := make([]string, 0, len(result.Signatures))
	for _, row := range result.Signatures {
		if row.Type == "" {
			return nil, ErrConflict
		}
		types = append(types, row.Type)
	}
	return types, nil
}

func requireEmptyDiskEdges(device *os.File, size int64) error {
	const inspected = 4 << 20
	const chunk = 64 << 10
	var buffer [chunk]byte
	for _, start := range []int64{0, size - inspected} {
		for offset := start; offset < start+inspected; offset += chunk {
			if _, err := device.ReadAt(buffer[:], offset); err != nil {
				return err
			}
			for _, octet := range buffer {
				if octet != 0 {
					return ErrConflict
				}
			}
		}
	}
	return nil
}
