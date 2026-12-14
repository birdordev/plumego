package localruntime

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
)

func readHostBlockDevices(ctx context.Context, names []string, blockRoot string) map[string]*HostBlockDevice {
	result := make(map[string]*HostBlockDevice, len(names))
	for _, name := range names {
		result[name] = nil
		if ctx.Err() != nil || !validLabel.MatchString(name) {
			continue
		}
		path := blockRoot + "/" + name
		before, err := os.Stat(path)
		if err != nil {
			continue
		}
		root, err := os.OpenRoot(path)
		if err != nil {
			continue
		}
		device := observeBlockDevice(ctx, root, name)
		closeErr := root.Close()
		after, err := os.Stat(path)
		if closeErr == nil && err == nil && os.SameFile(before, after) {
			result[name] = device
		}
	}
	// 独立分区与父磁盘的观测不一致时，独立条目保留为缺测。
	for _, disk := range result {
		if disk == nil {
			continue
		}
		for _, part := range disk.Partitions {
			if direct, configured := result[part.Name]; configured &&
				(direct == nil || direct.Number != part.Number || direct.SizeBytes != part.SizeBytes || direct.ReadOnly != part.ReadOnly) {
				result[part.Name] = nil
				disk.Partial = true
			}
		}
	}
	return result
}

func observeBlockDevice(ctx context.Context, root *os.Root, name string) *HostBlockDevice {
	part, ok := observePartition(root, name, "")
	if !ok {
		return nil
	}
	result := &HostBlockDevice{Number: part.Number, SizeBytes: part.SizeBytes, ReadOnly: part.ReadOnly}
	_, err := root.Stat("partition")
	switch {
	case err == nil:
		result.Partition = true
	case errors.Is(err, os.ErrNotExist):
		result.Partitions, result.Partial = blockPartitions(ctx, root)
	default:
		return nil
	}
	if size, err := strconv.ParseInt(blockAttribute(root, "queue/logical_block_size"), 10, 64); err == nil && size > 0 && size <= 1<<20 {
		result.LogicalBlockSize = &size
	}
	result.Removable = blockBoolean(root, "removable")
	if result.Number != blockAttribute(root, "dev") {
		return nil
	}
	return result
}

func blockPartitions(ctx context.Context, root *os.Root) ([]HostPartition, bool) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, true
	}
	const maxEntries = 256
	entries, readErr := dir.ReadDir(maxEntries + 1)
	closeErr := dir.Close()
	partial := len(entries) > maxEntries || closeErr != nil || readErr != nil && !errors.Is(readErr, io.EOF)
	entries = entries[:min(len(entries), maxEntries)]
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	var result []HostPartition
	for _, entry := range entries {
		if ctx.Err() != nil {
			return result, true
		}
		if !entry.IsDir() || !validLabel.MatchString(entry.Name()) {
			continue
		}
		prefix := entry.Name() + "/"
		if _, err := root.Stat(prefix + "partition"); err != nil {
			partial = partial || !errors.Is(err, os.ErrNotExist)
			continue
		}
		if len(result) == maxHostPartitions {
			return result, true
		}
		part, ok := observePartition(root, entry.Name(), prefix)
		partial = partial || !ok
		if ok {
			result = append(result, part)
		}
	}
	return result, partial
}

func observePartition(root *os.Root, name, prefix string) (HostPartition, bool) {
	number := blockAttribute(root, prefix+"dev")
	sectors, err := strconv.ParseInt(blockAttribute(root, prefix+"size"), 10, 64)
	ro := blockBoolean(root, prefix+"ro")
	const sectorBytes = 512
	if !validDeviceNumber(number) || err != nil || sectors < 0 || sectors > maxHostValue/sectorBytes || ro == nil {
		return HostPartition{}, false
	}
	if number != blockAttribute(root, prefix+"dev") {
		return HostPartition{}, false
	}
	return HostPartition{Name: name, Number: number, SizeBytes: sectors * sectorBytes, ReadOnly: *ro}, true
}

func blockBoolean(root *os.Root, path string) *bool {
	raw := blockAttribute(root, path)
	if raw != "0" && raw != "1" {
		return nil
	}
	value := raw == "1"
	return &value
}

func blockAttribute(root *os.Root, path string) string {
	file, err := root.Open(path)
	if err != nil {
		return ""
	}
	const capBytes = 128
	body, err := io.ReadAll(io.LimitReader(file, capBytes+1))
	if errors.Join(err, file.Close()) != nil || len(body) > capBytes {
		return ""
	}
	return strings.TrimSpace(string(body))
}
