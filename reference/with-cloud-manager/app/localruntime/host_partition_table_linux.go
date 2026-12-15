package localruntime

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"os/exec"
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
	output := limitedOutput{left: 16 << 10}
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
		table.Last >= diskBytes/table.SectorSize || len(table.Partitions) != 1 {
		return ErrConflict
	}
	part := table.Partitions[0]
	const linuxData = "0FC63DAF-8483-4772-8E79-3D69D8477DE4"
	if !strings.EqualFold(part.Type, linuxData) || !redfish.ValidUUID(strings.ToLower(part.UUID)) ||
		part.Start < table.First || part.Start > table.Last || part.Size <= 0 || part.Size-1 > table.Last-part.Start {
		return ErrConflict
	}
	return nil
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
	if _, err := disk.ReadAt(sector, table.SectorSize); err != nil {
		return 0, false, err
	}
	headerSize := binary.LittleEndian.Uint32(sector[12:])
	if string(sector[:8]) != "EFI PART" || headerSize < 92 || int64(headerSize) > table.SectorSize ||
		binary.LittleEndian.Uint64(sector[24:]) != 1 || binary.LittleEndian.Uint64(sector[48:]) != uint64(table.Last) {
		return 0, false, ErrConflict
	}
	expectedCRC := binary.LittleEndian.Uint32(sector[16:])
	clear(sector[16:20])
	if crc32.ChecksumIEEE(sector[:headerSize]) != expectedCRC {
		return 0, false, ErrConflict
	}
	backup := binary.LittleEndian.Uint64(sector[32:])
	if backup <= uint64(table.Last) || backup >= uint64(diskBytes/table.SectorSize) {
		return 0, false, ErrConflict
	}
	return int64(backup) - table.Last, backup == uint64(diskBytes/table.SectorSize-1), nil
}

func (table growthGPT) fingerprint() (string, error) {
	// GPT relocation changes Last, and the approved operation may change only the partition size.
	table.Last = 0
	part := table.Partitions[0]
	part.Size = 0
	table.Partitions = []growthGPTPart{part}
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

func writeGrowthGPT(ctx context.Context, disk *os.File, number, size int64) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	// Let an authorized write finish once dispatched, even if the connection is interrupted.
	command := exec.Command(sfdisk, "--lock=no", "--wipe=never", "--wipe-partitions=never",
		"-N", fmt.Sprint(number), pinnedPartitionDisk)
	command.ExtraFiles = []*os.File{disk}
	command.Env = []string{"LC_ALL=C"}
	command.Stdin = strings.NewReader(fmt.Sprintf("size=%d\n", size))
	if err := command.Start(); err != nil {
		return false, err
	}
	return true, command.Wait()
}
