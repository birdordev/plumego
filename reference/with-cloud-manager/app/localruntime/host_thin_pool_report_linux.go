package localruntime

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type thinPoolObservation struct {
	data, metadata, spare int64
	artifact              string
	healthy               bool
}

func inspectThinPool(group volumeGroupObservation, rows []thinLVReport, profile managedThinPool) (thinPoolObservation, error) {
	var pool, data, metadata, spare thinLVReport
	for _, row := range rows {
		if row.Name == profile.Name {
			if row.UUID != profile.UUID || row.Segment != "thin-pool" || pool.UUID != "" {
				return thinPoolObservation{}, ErrConflict
			}
			pool = row
		}
	}
	if pool.UUID == "" || pool.DataUUID == pool.MetadataUUID || !lvmUUID.MatchString(pool.DataUUID) || !lvmUUID.MatchString(pool.MetadataUUID) {
		return thinPoolObservation{}, ErrConflict
	}
	for _, row := range rows {
		var component *thinLVReport
		switch {
		case row.UUID == pool.DataUUID:
			component = &data
		case row.UUID == pool.MetadataUUID:
			component = &metadata
		case row.Role == "private,pool,spare":
			component = &spare
		default:
			continue
		}
		if row.Segment != "linear" || component.UUID != "" && *component != row {
			return thinPoolObservation{}, ErrConflict
		}
		*component = row
	}
	dataBytes, dataErr := strconv.ParseInt(data.Size, 10, 64)
	metadataBytes, metadataErr := strconv.ParseInt(metadata.Size, 10, 64)
	var spareBytes int64
	var spareErr error
	if spare.UUID != "" {
		spareBytes, spareErr = strconv.ParseInt(spare.Size, 10, 64)
	}
	extent := group.manifest.ExtentBytes
	if dataErr != nil || metadataErr != nil || spareErr != nil || !validThinPoolSizes(dataBytes, metadataBytes, extent) ||
		spareBytes < 0 || !hostValues(spareBytes) || spareBytes%extent != 0 || pool.Size != data.Size ||
		data.Role != "private,thin,pool,data" || metadata.Role != "private,thin,pool,metadata" {
		return thinPoolObservation{}, errors.Join(ErrConflict, dataErr, metadataErr, spareErr)
	}
	identity := digest(fmt.Appendf(nil, "%s\x00%s\x00%s\x00%s", group.artifact, pool.UUID, data.UUID, metadata.UUID))
	observed := thinPoolObservation{data: dataBytes, metadata: metadataBytes, spare: spareBytes, artifact: identity}
	if !healthyThinPoolForGrowth(pool) {
		return observed, nil
	}
	if err := verifyLiveThinPool(pool, data, metadata, dataBytes, metadataBytes); err != nil {
		return observed, err
	}
	observed.healthy = true
	return observed, nil
}

func healthyThinPoolForGrowth(pool thinLVReport) bool {
	attr := pool.Attributes
	return len(attr) == 10 && attr[0] == 't' && attr[1] == 'w' && attr[4] == 'a' &&
		pool.Health == "" && observablePoolUsage(pool.DataPercent) && observablePoolUsage(pool.MetadataPercent)
}

func observablePoolUsage(value string) bool {
	percent, err := strconv.ParseFloat(value, 64)
	return err == nil && percent >= 0 && percent < 100
}

func verifyLiveThinPool(pool, data, metadata thinLVReport, dataBytes, metadataBytes int64) error {
	_, poolPath, err := verifyThinKernelDevice(pool, "tpool", dataBytes)
	if err != nil {
		return err
	}
	dataName, _, err := verifyThinKernelDevice(data, "tdata", dataBytes)
	if err != nil {
		return err
	}
	metadataName, _, err := verifyThinKernelDevice(metadata, "tmeta", metadataBytes)
	if err != nil {
		return err
	}
	slaves, err := os.ReadDir(filepath.Join(poolPath, "slaves"))
	if err != nil || len(slaves) != 2 || dataName == metadataName {
		return errors.Join(ErrConflict, err)
	}
	for _, slave := range slaves {
		if slave.Name() != dataName && slave.Name() != metadataName {
			return ErrConflict
		}
	}
	return nil
}

func verifyThinKernelDevice(report thinLVReport, layer string, expected int64) (name, path string, retErr error) {
	number := report.Major + ":" + report.Minor
	if !validDeviceNumber(number) {
		return "", "", ErrConflict
	}
	path = "/sys/dev/block/" + number
	link, err := os.Readlink(path)
	if err != nil {
		return "", "", err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return "", "", err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	dmUUID := "LVM-" + strings.ReplaceAll(report.GroupUUID+report.UUID, "-", "")
	if layer != "" {
		dmUUID += "-" + layer
	}
	if blockAttribute(root, "dev") != number || blockAttribute(root, "dm/uuid") != dmUUID ||
		blockAttribute(root, "size") != strconv.FormatInt(expected/512, 10) ||
		blockAttribute(root, "dm/suspended") != "0" {
		return "", "", ErrConflict
	}
	return filepath.Base(link), path, nil
}

func (o thinPoolObservation) hasGrowthSpace(request thinPoolGrowthManifest, group volumeGroupObservation) bool {
	if !o.healthy || o.data != request.DataBefore || o.metadata != request.MetadataBefore {
		return false
	}
	extent := group.manifest.ExtentBytes
	bytes := request.DataTarget - o.data + request.MetadataTarget - o.metadata + max(0, request.MetadataTarget-o.spare)
	return bytes/extent <= group.freeExtents
}
