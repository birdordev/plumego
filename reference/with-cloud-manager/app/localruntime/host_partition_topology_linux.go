package localruntime

import (
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
)

type growthKernelPartition struct {
	number, readOnly string
	sizeBytes        int64
}

type partitionKernelTransition struct {
	number, beforeBytes int64
	discover            bool
}

func readGrowthPartitions(table growthGPT, diskNumber, onlineSource string, requireIdle bool, transition partitionKernelTransition) (partitions map[int64]growthKernelPartition, retErr error) {
	root, err := os.OpenRoot("/sys/dev/block/" + diskNumber)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	if blockAttribute(root, "dev") != diskNumber || blockAttribute(root, "ro") != "0" {
		return nil, ErrConflict
	}
	if requireIdle || onlineSource != "" {
		if err := requireNoBlockHolders(root, "holders"); err != nil {
			return nil, err
		}
	}
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	const entryLimit = 512
	entries, readErr := dir.ReadDir(entryLimit + 1)
	closeErr := dir.Close()
	if readErr != nil && !errors.Is(readErr, io.EOF) || closeErr != nil || len(entries) > entryLimit {
		return nil, errors.Join(ErrConflict, readErr, closeErr)
	}
	byIndex := make(map[int64]growthGPTPart, len(table.Partitions))
	for _, part := range table.Partitions {
		byIndex[part.number()] = part
	}
	partitions = make(map[int64]growthKernelPartition, len(byIndex))
	numbers := map[string]bool{diskNumber: true}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		prefix := entry.Name() + "/"
		_, err := root.Stat(prefix + "partition")
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		index, indexErr := strconv.ParseInt(blockAttribute(root, prefix+"partition"), 10, 64)
		start, startErr := strconv.ParseInt(blockAttribute(root, prefix+"start"), 10, 64)
		size, sizeErr := strconv.ParseInt(blockAttribute(root, prefix+"size"), 10, 64)
		number, mode := blockAttribute(root, prefix+"dev"), blockAttribute(root, prefix+"ro")
		part, found := byIndex[index]
		_, duplicate := partitions[index]
		sectorScale := table.SectorSize / 512
		expectedSize := part.Size * sectorScale
		previousSize := transition.number == index && transition.beforeBytes == size*512
		discoveredGrowth := transition.discover && number == onlineSource && size > 0 && size < expectedSize
		if indexErr != nil || startErr != nil || sizeErr != nil || !found || duplicate ||
			start != part.Start*sectorScale || size != expectedSize && !previousSize && !discoveredGrowth ||
			!validDeviceNumber(number) || numbers[number] || mode != "0" && mode != "1" {
			return nil, errors.Join(ErrConflict, indexErr, startErr, sizeErr)
		}
		if requireIdle || number == onlineSource {
			if err := requireNoBlockHolders(root, prefix+"holders"); err != nil {
				return nil, err
			}
		}
		numbers[number] = true
		partitions[index] = growthKernelPartition{number: number, readOnly: mode, sizeBytes: size * 512}
	}
	if len(partitions) != len(byIndex) {
		return nil, ErrConflict
	}
	if requireIdle {
		if err := requireNoBlockConsumers(numbers); err != nil {
			return nil, err
		}
	} else if onlineSource != "" {
		if err := requireNoBlockSwaps(map[string]bool{diskNumber: true, onlineSource: true}); err != nil {
			return nil, err
		}
	}
	return partitions, nil
}

func requireNoBlockHolders(root *os.Root, path string) error {
	dir, err := root.Open(path)
	if err != nil {
		return err
	}
	items, readErr := dir.Readdirnames(1)
	closeErr := dir.Close()
	if len(items) != 0 || !errors.Is(readErr, io.EOF) || closeErr != nil {
		return errors.Join(ErrConflict, readErr, closeErr)
	}
	return nil
}

func requireNoBlockConsumers(numbers map[string]bool) error {
	const mountLimit = 512 << 10
	mounts := readHostFile("/proc/self/mountinfo", mountLimit)
	if len(mounts) == 0 || len(mounts) >= mountLimit {
		return errObservation
	}
	for line := range strings.SplitSeq(string(mounts), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && numbers[fields[2]] {
			return ErrConflict
		}
	}
	return requireNoBlockSwaps(numbers)
}

func requireNoBlockSwaps(numbers map[string]bool) error {
	const swapLimit = 128 << 10
	swaps := readHostFile("/proc/swaps", swapLimit)
	if len(swaps) == 0 || len(swaps) >= swapLimit {
		return errObservation
	}
	_, entries, _ := strings.Cut(string(swaps), "\n")
	for line := range strings.SplitSeq(entries, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		info, err := os.Stat(mountUnescape.Replace(fields[0]))
		if err != nil {
			// The kernel's whole-disk reread also rejects consumers outside this namespace.
			return errors.Join(ErrConflict, err)
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || numbers[linuxDeviceNumber(uint64(stat.Dev))] ||
			info.Mode()&os.ModeDevice != 0 && numbers[linuxDeviceNumber(uint64(stat.Rdev))] {
			return ErrConflict
		}
	}
	return nil
}
