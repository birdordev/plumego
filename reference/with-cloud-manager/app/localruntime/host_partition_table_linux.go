package localruntime

import (
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"with-cloud-manager/internal/provider/redfish"
)

const sfdisk = "/usr/sbin/sfdisk"
const pinnedPartitionDisk = "/proc/self/fd/3"

type growthGPT struct {
	Label      string          `json:"label"`
	ID         string          `json:"id"`
	Device     string          `json:"device"`
	Unit       string          `json:"unit"`
	First      int64           `json:"firstlba"`
	Last       int64           `json:"lastlba"`
	SectorSize int64           `json:"sectorsize"`
	Partitions []growthGPTPart `json:"partitions"`
}

type growthGPTPart struct {
	Node  string `json:"node"`
	Start int64  `json:"start"`
	Size  int64  `json:"size"`
	Type  string `json:"type"`
	UUID  string `json:"uuid"`
	Name  string `json:"name"`
	Attrs string `json:"attrs"`
}

func readGrowthGPT(ctx context.Context, disk *os.File) (growthGPT, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, sfdisk, "--json", pinnedPartitionDisk)
	command.ExtraFiles = []*os.File{disk}
	command.Env = []string{"LC_ALL=C"}
	output := limitedOutput{left: 128 << 10}
	command.Stdout = &output
	if err := command.Run(); err != nil {
		return growthGPT{}, errors.Join(err, ctx.Err())
	}
	var result struct {
		Table growthGPT `json:"partitiontable"`
	}
	decoder := json.NewDecoder(&output.Buffer)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return growthGPT{}, ErrConflict
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return growthGPT{}, ErrConflict
	}
	return result.Table, nil
}

func (table growthGPT) validate(uuid string, diskBytes int64) error {
	if table.Label != "gpt" || table.Unit != "sectors" || table.Device != pinnedPartitionDisk ||
		!strings.EqualFold(table.ID, uuid) || table.SectorSize != 512 && table.SectorSize != 4096 ||
		diskBytes <= 0 || diskBytes%table.SectorSize != 0 || table.First < 2 || table.Last < table.First ||
		table.Last >= diskBytes/table.SectorSize || len(table.Partitions) == 0 || len(table.Partitions) > maxGrowthPartitions {
		return ErrConflict
	}
	byStart := slices.Clone(table.Partitions)
	slices.SortFunc(byStart, func(a, b growthGPTPart) int {
		return cmp.Compare(a.Start, b.Start)
	})
	ids := make(map[string]bool, len(byStart))
	indexes := make(map[int64]bool, len(byStart))
	next := table.First
	for _, part := range byStart {
		index := part.number()
		id := strings.ToLower(part.UUID)
		if index == 0 || indexes[index] || ids[id] || !redfish.ValidUUID(id) ||
			!redfish.ValidUUID(strings.ToLower(part.Type)) || part.Start < next || part.Start > table.Last ||
			part.Size <= 0 || part.Size-1 > table.Last-part.Start {
			return ErrConflict
		}
		next = part.Start + part.Size
		indexes[index], ids[id] = true, true
	}
	return nil
}

const maxGrowthPartitions = 128

func (part growthGPTPart) number() int64 {
	raw, ok := strings.CutPrefix(part.Node, pinnedPartitionDisk+"p")
	index, err := strconv.ParseInt(raw, 10, 64)
	if !ok || err != nil || index < 1 || index > maxGrowthPartitions || strconv.FormatInt(index, 10) != raw {
		return 0
	}
	return index
}

func (table growthGPT) targetEnd(part growthGPTPart, diskBytes, footer int64) int64 {
	end := diskBytes/table.SectorSize - footer
	for _, neighbor := range table.Partitions {
		if neighbor.Start > part.Start && neighbor.Start < end {
			end = neighbor.Start
		}
	}
	const alignment = 1 << 20
	return end * table.SectorSize / alignment * alignment
}

func readGPTFooter(disk *os.File, table growthGPT, diskBytes int64) (int64, bool, error) {
	sector := make([]byte, table.SectorSize)
	if _, err := disk.ReadAt(sector, 0); err != nil {
		return 0, false, err
	}
	if binary.LittleEndian.Uint16(sector[510:]) != 0xaa55 || sector[450] != 0xee ||
		sector[466] != 0 || sector[482] != 0 || sector[498] != 0 {
		return 0, false, ErrConflict
	}
	sector, err := readGrowthGPTHeader(disk, table.SectorSize, 1)
	if err != nil || binary.LittleEndian.Uint64(sector[48:]) != uint64(table.Last) {
		return 0, false, errors.Join(ErrConflict, err)
	}
	backup := binary.LittleEndian.Uint64(sector[32:])
	if backup <= uint64(table.Last) || backup >= uint64(diskBytes/table.SectorSize) {
		return 0, false, ErrConflict
	}
	return int64(backup) - table.Last, backup == uint64(diskBytes/table.SectorSize-1), nil
}

func readGrowthGPTHeader(disk *os.File, sectorSize, lba int64) ([]byte, error) {
	header := make([]byte, sectorSize)
	if _, err := disk.ReadAt(header, lba*sectorSize); err != nil {
		return nil, err
	}
	headerSize := binary.LittleEndian.Uint32(header[12:])
	if string(header[:8]) != "EFI PART" || headerSize < 92 || int64(headerSize) > sectorSize ||
		binary.LittleEndian.Uint64(header[24:]) != uint64(lba) {
		return nil, ErrConflict
	}
	expectedCRC := binary.LittleEndian.Uint32(header[16:])
	clear(header[16:20])
	if crc32.ChecksumIEEE(header[:headerSize]) != expectedCRC {
		return nil, ErrConflict
	}
	binary.LittleEndian.PutUint32(header[16:], expectedCRC)
	return header, nil
}

func (table growthGPT) fingerprint(target int64) (string, error) {
	// GPT relocation changes Last, and the approved operation may change only the partition size.
	table.Last = 0
	table.Partitions = slices.Clone(table.Partitions)
	for index := range table.Partitions {
		if table.Partitions[index].number() == target {
			table.Partitions[index].Size = 0
		}
	}
	payload, err := json.Marshal(table)
	if err != nil {
		return "", err
	}
	return digest(payload), nil
}

func openGrowthDisk(ctx context.Context, path string, execute bool) (*os.File, *syscall.Stat_t, error) {
	flags, lock := os.O_RDONLY, syscall.LOCK_SH
	if execute {
		flags, lock = os.O_RDWR, syscall.LOCK_EX
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode()&os.ModeDevice == 0 || info.Mode()&os.ModeCharDevice != 0 {
		return nil, nil, errors.Join(ErrConflict, err)
	}
	file, err := os.OpenFile(path, flags|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	pinned, err := file.Stat()
	if err != nil || !os.SameFile(info, pinned) {
		return nil, nil, errors.Join(ErrConflict, err, file.Close())
	}
	stat, valid := pinned.Sys().(*syscall.Stat_t)
	if !valid {
		return nil, nil, errors.Join(ErrConflict, file.Close())
	}
	if err := lockGrowthDisk(ctx, file, lock); err != nil {
		return nil, nil, errors.Join(err, file.Close())
	}
	return file, stat, nil
}

func lockGrowthDisk(ctx context.Context, disk *os.File, mode int) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := syscall.Flock(int(disk.Fd()), mode|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-ticker.C:
		}
	}
}

func writeGrowthGPT(ctx context.Context, disk *os.File, number, size int64, online bool) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	// Let an authorized write finish once dispatched, even if the connection is interrupted.
	args := []string{"--lock=no", "--wipe=never", "--wipe-partitions=never"}
	if online {
		args = append(args, "--no-reread", "--no-tell-kernel")
	}
	command := exec.Command(sfdisk, append(args, "-N", fmt.Sprint(number), pinnedPartitionDisk)...)
	command.ExtraFiles = []*os.File{disk}
	command.Env = []string{"LC_ALL=C"}
	command.Stdin = strings.NewReader(fmt.Sprintf("size=%d\n", size))
	if err := command.Start(); err != nil {
		return false, err
	}
	return true, command.Wait()
}
