package fleet

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

//go:embed scripts/drill-api-audit.sh
var drillAPIAuditScript string

type probeAuditEvent struct {
	APIVersion string    `json:"apiVersion"`
	Kind       string    `json:"kind"`
	AuditID    string    `json:"auditID"`
	Stage      string    `json:"stage"`
	RequestURI string    `json:"requestURI"`
	Verb       string    `json:"verb"`
	ReceivedAt time.Time `json:"requestReceivedTimestamp"`
	AuditedAt  time.Time `json:"stageTimestamp"`
	Response   struct {
		Code int `json:"code"`
	} `json:"responseStatus"`
}

func findProbeAudit(data []byte, probe DrillAPIProbe) (time.Time, error) {
	var found time.Time
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		var event probeAuditEvent
		err := dec.Decode(&event)
		if errors.Is(err, io.EOF) {
			return found, nil
		}
		if err != nil {
			return time.Time{}, errors.New("cannot decode matched API audit record")
		}
		if event.AuditID != probe.AuditID || event.Stage != "ResponseComplete" {
			continue
		}
		if !found.IsZero() || event.APIVersion != "audit.k8s.io/v1" || event.Kind != "Event" ||
			event.RequestURI != probeNamespacePath || event.Verb != "get" || event.Response.Code != 200 ||
			event.ReceivedAt.IsZero() || event.ReceivedAt.After(event.AuditedAt) || !probe.inWindow(event.ReceivedAt) ||
			!probe.inWindow(event.AuditedAt) {
			return time.Time{}, errors.New("API audit record is inconsistent with the fixed endpoint probe")
		}
		found = event.AuditedAt
	}
}

func (p DrillAPIProbe) inWindow(timestamp time.Time) bool {
	const clockSkew = 30 * time.Second
	return !timestamp.IsZero() && !timestamp.Before(p.StartedAt.Add(-clockSkew)) && !timestamp.After(p.FinishedAt.Add(clockSkew))
}

type drillAuditServer struct {
	node Node
	uid  string
}

func (s Station) bindProbeBackend(ctx context.Context, sample DrillSample, probe DrillAPIProbe) (DrillAPIProbe, error) {
	servers := make([]drillAuditServer, 0, 3)
	for i, planned := range s.Plan.Nodes[:3] {
		observed := sample.Observation.Nodes[i]
		if observed.Name != planned.Name || observed.Role != "server" {
			return probe, errors.New("API probe observation does not match the approved Server nodes")
		}
		if drillReady(observed) {
			servers = append(servers, drillAuditServer{node: planned, uid: observed.UID})
		}
	}
	if len(servers) < 2 {
		return probe, errors.New("API probe requires at least two healthy Server nodes")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for {
		var err error
		probe, err = s.readProbeAudits(ctx, servers, probe)
		if err != nil || probe.Backend != "" {
			return probe, err
		}
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return probe, fmt.Errorf("no matching API audit record on the healthy Servers: %w", ctx.Err())
		case <-timer.C:
		}
	}
}

func (s Station) readProbeAudits(ctx context.Context, servers []drillAuditServer, probe DrillAPIProbe) (DrillAPIProbe, error) {
	type result struct {
		server drillAuditServer
		at     time.Time
		err    error
	}
	matches := make(chan result, len(servers))
	for _, server := range servers {
		go func() {
			data, err := s.Remote.Run(ctx, server.node, drillAPIAuditScript, []string{server.node.SystemID, probe.AuditID}, nil)
			var at time.Time
			if err == nil {
				at, err = findProbeAudit(data, probe)
			}
			matches <- result{server, at, err}
		}()
	}
	var readErr error
	bound := probe
	for range servers {
		match := <-matches
		if match.err != nil {
			readErr = errors.Join(readErr, fmt.Errorf("read API audit on %s: %w", match.server.node.Name, match.err))
		} else if !match.at.IsZero() {
			if bound.Backend != "" {
				readErr = errors.Join(readErr, errors.New("multiple Servers reported the same API probe"))
			}
			bound.Backend, bound.BackendUID, bound.AuditedAt = match.server.node.Name, match.server.uid, match.at
		}
	}
	if readErr != nil {
		return probe, readErr
	}
	return bound, nil
}
