package localruntime

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"with-cloud-manager/internal/provider"
)

func (a agent) pollDockerLogs(ctx context.Context, source dockerSource) error {
	return a.pollContainerLogs(ctx, source.Name, func(ctx context.Context, work ContainerLog) ([]provider.DiagnosticLine, error) {
		client, closeClient, err := localDockerClient(source.Socket)
		if err != nil {
			return nil, err
		}
		defer closeClient()
		return dockerDiagnosticLines(ctx, client, "http://docker", source, work)
	})
}

func dockerDiagnosticLines(ctx context.Context, client *http.Client, base string, source dockerSource, work ContainerLog) (lines []provider.DiagnosticLine, retErr error) {
	if err := source.verifyEngine(ctx, client, base); err != nil {
		return nil, err
	}
	before, err := inspectMonitoredContainer(ctx, client, base, source, work.UID)
	if err != nil || !sameContainerStart(before.State.StartedAt, work.Started) {
		return nil, errors.Join(errObservation, err)
	}
	since := fmt.Sprintf("%d.%09d", work.Started.Unix(), work.Started.Nanosecond())
	query := url.Values{"stdout": {"true"}, "stderr": {"true"}, "timestamps": {"true"}, "tail": {strconv.Itoa(work.Lines)}, "since": {since}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/containers/"+work.UID+"/logs?"+query.Encode(), nil)
	if err != nil {
		return nil, errObservation
	}
	response, err := client.Do(req)
	if err != nil {
		return nil, errObservation
	}
	defer func() { retErr = errors.Join(retErr, response.Body.Close()) }()
	if response.StatusCode != http.StatusOK {
		return nil, errObservation
	}
	const budget = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(response.Body, budget+1))
	if err != nil || len(raw) > budget {
		return nil, errors.Join(errObservation, err)
	}
	after, err := inspectMonitoredContainer(ctx, client, base, source, work.UID)
	if err != nil || !sameContainerStart(after.State.StartedAt, work.Started) {
		return nil, errors.Join(errObservation, err)
	}
	if err := source.verifyEngine(ctx, client, base); err != nil {
		return nil, err
	}
	result, err := projectDockerLogs(raw, before.Config.Tty, work.Lines)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(result, func(line provider.DiagnosticLine) bool { return line.Time.Before(work.Started) }), nil
}

func sameContainerStart(a, b time.Time) bool {
	return !a.IsZero() && a.Truncate(time.Microsecond).Equal(b.Truncate(time.Microsecond))
}

func projectDockerLogs(raw []byte, tty bool, limit int) ([]provider.DiagnosticLine, error) {
	if tty {
		return provider.ProjectDiagnosticLines(raw, limit), nil
	}
	var stdout, stderr bytes.Buffer
	for len(raw) != 0 {
		if len(raw) < 8 || raw[1] != 0 || raw[2] != 0 || raw[3] != 0 {
			return nil, errObservation
		}
		size, stream := int(binary.BigEndian.Uint32(raw[4:8])), raw[0]
		raw = raw[8:]
		if size < 0 || size > len(raw) {
			return nil, errObservation
		}
		switch stream {
		case 1:
			stdout.Write(raw[:size])
		case 2:
			stderr.Write(raw[:size])
		default:
			return nil, errObservation
		}
		raw = raw[size:]
	}
	lines := append(provider.ProjectDiagnosticLines(stdout.Bytes(), limit), provider.ProjectDiagnosticLines(stderr.Bytes(), limit)...)
	slices.SortStableFunc(lines, func(a, b provider.DiagnosticLine) int { return a.Time.Compare(b.Time) })
	return lines[max(0, len(lines)-limit):], nil
}
