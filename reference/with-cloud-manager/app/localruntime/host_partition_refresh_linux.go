package localruntime

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
)

func verifiedPartitionTable(disk *os.File, table growthGPT, diskBytes int64) (string, error) {
	last := diskBytes/table.SectorSize - 1
	primary, err := readGrowthGPTHeader(disk, table.SectorSize, 1)
	if err != nil {
		return "", err
	}
	backup, err := readGrowthGPTHeader(disk, table.SectorSize, last)
	if err != nil {
		return "", err
	}
	if binary.LittleEndian.Uint64(primary[32:]) != uint64(last) ||
		binary.LittleEndian.Uint64(backup[32:]) != 1 || !bytes.Equal(primary[40:72], backup[40:72]) ||
		!bytes.Equal(primary[80:92], backup[80:92]) || binary.LittleEndian.Uint64(primary[40:]) != uint64(table.First) ||
		binary.LittleEndian.Uint64(primary[48:]) != uint64(table.Last) {
		return "", ErrConflict
	}
	entries, err := readVerifiedGPTEntries(disk, primary, table.SectorSize, 2, table.First)
	if err != nil {
		return "", err
	}
	copyEntries, err := readVerifiedGPTEntries(disk, backup, table.SectorSize, table.Last+1, last)
	if err != nil {
		return "", err
	}
	if !bytes.Equal(entries, copyEntries) {
		return "", ErrConflict
	}
	return digest(bytes.Join([][]byte{primary, entries, backup, copyEntries}, nil)), nil
}

func readVerifiedGPTEntries(disk *os.File, header []byte, sector, minimum, limit int64) ([]byte, error) {
	count := int64(binary.LittleEndian.Uint32(header[80:]))
	width := int64(binary.LittleEndian.Uint32(header[84:]))
	if count <= 0 || count > maxGrowthPartitions || width < 128 || width > 1024 || width&(width-1) != 0 {
		return nil, ErrConflict
	}
	start := binary.LittleEndian.Uint64(header[72:])
	length := count * width
	sectors := (length + sector - 1) / sector
	if limit < minimum || start < uint64(minimum) || start > uint64(limit) || sectors > limit-int64(start) {
		return nil, ErrConflict
	}
	entries := make([]byte, length)
	if _, err := disk.ReadAt(entries, int64(start)*sector); err != nil {
		return nil, err
	}
	if crc32.ChecksumIEEE(entries) != binary.LittleEndian.Uint32(header[88:]) {
		return nil, ErrConflict
	}
	return entries, nil
}

func (o partitionGrowthObservation) refreshBaseline() string {
	return digest(fmt.Appendf(nil, "%s\x00%s", o.baseline, o.persisted))
}
