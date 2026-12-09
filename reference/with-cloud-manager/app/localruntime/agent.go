package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
)

type agent struct {
	config    collectorConfig
	id        string
	target    *url.URL
	transport http.RoundTripper
}

func runAgent(ctx context.Context, args []string, target *url.URL, output io.Writer, transport http.RoundTripper) error {
	cfg, err := readCollectorConfig(args[4])
	if err != nil {
		return err
	}
	agent := agent{config: cfg, id: args[3], target: target.JoinPath(args[3]), transport: transport}
	if args[0] == "collect" {
		return agent.runOnce(ctx, output, false)
	}
	return agent.watch(ctx, output)
}

func (a agent) watch(ctx context.Context, output io.Writer) error {
	for ctx.Err() == nil {
		err := a.runOnce(ctx, io.Discard, true)
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			var status *projecthttp.StatusError
			if errors.As(err, &status) && (status.Status == http.StatusForbidden || status.Status == http.StatusNotFound) {
				return err
			}
			if _, writeErr := fmt.Fprintln(output, "local runtime observation did not complete"); writeErr != nil {
				return writeErr
			}
		}
		timer := time.NewTimer(20 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	return ctx.Err()
}

func (a agent) runOnce(ctx context.Context, output io.Writer, operations bool) error {
	data, err := privateFile(a.config.TokenFile, 4096)
	if err != nil {
		return err
	}
	token := strings.TrimSpace(string(data))
	plan := projecthttp.Request{Target: a.target.JoinPath("observation"), Method: http.MethodGet, Status: http.StatusOK}
	var response bytes.Buffer
	if err := projecthttp.Run(ctx, plan, token, nil, &response, a.transport); err != nil {
		return err
	}
	var binding Connector
	if json.Unmarshal(response.Bytes(), &binding) != nil || binding.ID != a.id ||
		binding.Sequence < 0 || binding.Sequence == math.MaxInt64 {
		return errObservation
	}
	if binding.Status == "revoked" {
		return &projecthttp.StatusError{Status: http.StatusForbidden}
	}

	sampleBudget := 12 * time.Second
	if len(a.config.KubernetesProfiles) != 0 || a.config.Docker != nil && a.config.Docker.CollectStats {
		sampleBudget = 25 * time.Second
	}
	sampling, cancel := context.WithTimeout(ctx, sampleBudget)
	items, sampleErr := collectRuntime(sampling, a.config)
	cancel()
	report := Report{Sequence: binding.Sequence + 1}
	if sampleErr == nil {
		report.Resources = &items
	}
	body, err := json.Marshal(report)
	if err != nil {
		return err
	}
	plan = projecthttp.Request{Target: a.target.JoinPath("observation"), Method: http.MethodPut, Status: http.StatusOK, Body: body}
	err = projecthttp.Run(ctx, plan, token, nil, output, a.transport)
	if err == nil && operations && a.config.managedOperations() {
		err = a.runOperation(ctx, token)
	}
	return errors.Join(err, sampleErr)
}

func collectRuntime(ctx context.Context, config collectorConfig) ([]Resource, error) {
	items := []Resource{}
	for _, backend := range []struct {
		config *vmSource
		kind   string
	}{{config.Colima, "colima-profile"}, {config.Lima, "lima-vm"}} {
		if backend.config == nil {
			continue
		}
		observed, err := collectVMs(ctx, *backend.config, backend.kind)
		if err != nil {
			return nil, err
		}
		items = append(items, observed...)
	}
	if config.Docker != nil {
		observed, err := collectDocker(ctx, *config.Docker)
		if err != nil {
			return nil, err
		}
		items = append(items, observed...)
	}
	for _, path := range config.KubernetesProfiles {
		source, err := loadKubernetesSource(path)
		if err != nil {
			return nil, err
		}
		observed, err := collectKubernetes(ctx, source)
		if err != nil {
			return nil, err
		}
		items = append(items, observed...)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	if !(Report{Sequence: 1, Resources: &items}).valid() {
		return nil, errObservation
	}
	return items, nil
}
