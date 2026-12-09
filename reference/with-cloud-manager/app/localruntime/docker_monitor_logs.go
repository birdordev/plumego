package localruntime

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/internal/provider"
)

func (a agent) pollDockerLogs(ctx context.Context, source dockerSource) error {
	ctx, cancel := context.WithTimeout(ctx, 16*time.Second)
	defer cancel()
	token, err := a.token()
	if err != nil {
		return err
	}
	var reply bytes.Buffer
	target := a.target.JoinPath("container-monitor", source.Name, "logs")
	claim := projecthttp.Request{Target: target.JoinPath("claim"), Method: http.MethodPost, Status: http.StatusOK}
	if err := projecthttp.Run(ctx, claim, token, nil, &reply, a.transport); err != nil {
		return err
	}
	var job containerLogClaim
	if err := json.Unmarshal(reply.Bytes(), &job); err != nil {
		return errObservation
	}
	if job.Work == nil {
		return nil
	}
	work := job.Work
	if !validLabel.MatchString(job.Lease) || !validLabel.MatchString(work.ID) || !validSHA(work.UID) ||
		work.Lines < 1 || work.Lines > 100 || work.Started.IsZero() || time.Now().After(work.ExpiresAt) {
		return errObservation
	}
	receipt := ContainerLogReceipt{Lease: job.Lease, Status: "unavailable"}
	client, closeClient, err := localDockerClient(source.Socket)
	if err == nil {
		defer closeClient()
		readCtx, stop := context.WithTimeout(ctx, 8*time.Second)
		records, err := dockerDiagnosticLines(readCtx, client, "http://docker", source, *work)
		stop()
		if err == nil {
			receipt.Status, receipt.Lines = "ready", records
		}
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	return projecthttp.Run(ctx, projecthttp.Request{Target: target.JoinPath("results", work.ID), Method: http.MethodPut,
		Status: http.StatusOK, Body: raw}, token, nil, io.Discard, a.transport)
}

func dockerDiagnosticLines(ctx context.Context, client *http.Client, base string, source dockerSource, work ContainerLog) ([]provider.DiagnosticLine, error) {
	if !dockerEngineMatches(ctx, client, base, source.EngineID) {
		return nil, errObservation
	}
	before, err := inspectMonitoredContainer(ctx, client, base, source, work.UID)
	if err != nil || !sameContainerStart(before.State.StartedAt, work.Started) {
		return nil, errObservation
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
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, errObservation
	}
	const budget = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(response.Body, budget+1))
	if err != nil || len(raw) > budget {
		return nil, errObservation
	}
	after, err := inspectMonitoredContainer(ctx, client, base, source, work.UID)
	if err != nil || !sameContainerStart(after.State.StartedAt, work.Started) || !dockerEngineMatches(ctx, client, base, source.EngineID) {
		return nil, errObservation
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
