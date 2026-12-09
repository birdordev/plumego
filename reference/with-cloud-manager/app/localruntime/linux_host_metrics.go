package localruntime

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"

	"with-cloud-manager/internal/provider/redfish"
)

type linuxHostSource struct {
	Name       string `json:"name"`
	SystemUUID string `json:"system_uuid"`
}

func (s linuxHostSource) valid() bool {
	return validLabel.MatchString(s.Name) &&
		redfish.ValidUUID(s.SystemUUID) && s.SystemUUID == strings.ToLower(s.SystemUUID) &&
		s.SystemUUID != "ffffffff-ffff-ffff-ffff-ffffffffffff"
}

func readLinuxHost(ctx context.Context, source linuxHostSource) (Resource, error) {
	card, err := linuxHardwareIdentity()
	if err != nil || card != source.SystemUUID {
		return Resource{}, errObservation
	}
	sample, usage, err := sampleProcUsage(ctx, readLinuxProc, "linux-host", "linux-proc")
	if err != nil {
		return Resource{}, err
	}
	current, err := linuxHardwareIdentity()
	if err != nil || current != card {
		return Resource{}, errObservation
	}
	return Resource{Kind: "linux-host", ID: "linux-host:" + card, Name: source.Name, State: "running",
		Runtime: "linux", CPU: sample.cores, MemoryBytes: sample.memTotal, Utilization: usage}, nil
}

func linuxHardwareIdentity() (string, error) {
	f, err := os.Open("/sys/class/dmi/id/product_uuid")
	if err != nil {
		return "", errObservation
	}
	defer func() { _ = f.Close() }()
	body, err := io.ReadAll(io.LimitReader(f, 80))
	if err != nil || len(body) == 80 {
		return "", errObservation
	}
	return strings.ToLower(strings.TrimSpace(string(body))), nil
}

func readLinuxProc(ctx context.Context) ([]byte, error) {
	var out bytes.Buffer
	for _, path := range []string{"/proc/uptime", "/proc/stat", "/proc/meminfo"} {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file, err := os.Open(path)
		if err != nil {
			return nil, errObservation
		}
		if err := errors.Join(appendProcFile(&out, file), file.Close()); err != nil {
			return nil, errObservation
		}
	}
	return out.Bytes(), nil
}
