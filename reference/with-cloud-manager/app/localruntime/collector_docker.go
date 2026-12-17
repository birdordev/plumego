package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"time"
)

const (
	projectLabel = "com.docker.compose.project"
	serviceLabel = "com.docker.compose.service"
	volumeLabel  = "com.docker.compose.volume"
	networkLabel = "com.docker.compose.network"
)

var errDockerAbsent = errors.New("requested Docker object is absent")

type dockerContainer struct {
	ID     string
	State  string
	Names  []string
	Labels map[string]string
}

type dockerObject struct {
	Name   string
	Labels map[string]string
}

func collectDocker(ctx context.Context, config dockerSource) ([]Resource, error) {
	client, close, err := localDockerClient(config.Socket)
	if err != nil {
		return nil, err
	}
	defer close()
	return readDocker(ctx, client, "http://docker", config)
}

func localDockerClient(socket string) (*http.Client, func(), error) {
	info, err := os.Stat(socket)
	if err != nil {
		return nil, nil, errors.Join(errObservation, err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return nil, nil, errObservation
	}
	transport := &http.Transport{MaxConnsPerHost: 4, DisableCompression: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}}
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	return client, transport.CloseIdleConnections, nil
}

func readDocker(ctx context.Context, client *http.Client, base string, cfg dockerSource) ([]Resource, error) {
	info, err := readEngineInfo(ctx, client, base)
	if err != nil || info.ID != cfg.EngineID {
		return nil, errors.Join(errObservation, err)
	}

	containers, networks, volumes, err := listComposeInventory(ctx, client, base)
	if err != nil {
		return nil, err
	}
	items, err := projectDocker(cfg, containers, networks, volumes)
	if err != nil {
		return nil, err
	}
	items[0].CPU, items[0].MemoryBytes = info.NCPU, info.MemTotal
	items[0].Kiri = info.Kiri
	if info.Kiri != nil {
		if err := info.Kiri.collectEnvironments(ctx, client, base, cfg); err != nil {
			return nil, err
		}
		if info.Kiri.Stopped {
			items[0].State = "stopped"
		} else if info.Kiri.ReadOnly {
			items[0].State = "degraded"
		}
	}
	if cfg.CollectStats {
		sampling, cancel := context.WithTimeout(ctx, 7*time.Second)
		sampleDockerStats(sampling, client, base, items, info.Kiri != nil)
		cancel()
	}
	after, err := readEngineInfo(ctx, client, base)
	if err != nil || after.ID != info.ID {
		return nil, errors.Join(errObservation, err)
	}
	return items, nil
}

func listComposeInventory(ctx context.Context, client *http.Client, base string) ([]dockerContainer, []dockerObject, []dockerObject, error) {
	filters, err := json.Marshal(map[string][]string{"label": {projectLabel}})
	if err != nil {
		return nil, nil, nil, err
	}
	query := url.Values{"filters": {string(filters)}}.Encode()
	var containers []dockerContainer
	var networks []dockerObject
	var volumes struct {
		Volumes  []dockerObject
		Warnings []string
	}
	if err := dockerGet(ctx, client, base, "/containers/json", query+"&all=1", &containers); err != nil {
		return nil, nil, nil, err
	}
	if err := dockerGet(ctx, client, base, "/networks", query, &networks); err != nil {
		return nil, nil, nil, err
	}
	if err := dockerGet(ctx, client, base, "/volumes", query, &volumes); err != nil || len(volumes.Warnings) != 0 {
		return nil, nil, nil, errors.Join(errObservation, err)
	}
	return containers, networks, volumes.Volumes, nil
}

func dockerGet(ctx context.Context, client *http.Client, base, path, query string, out any) (retErr error) {
	const maxBody = 2 << 20
	target := base + path
	if query != "" {
		target += "?" + query
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return errors.Join(errObservation, err)
	}
	req.Header.Set("Accept", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return errors.Join(errObservation, err)
	}
	defer func() {
		if err := res.Body.Close(); err != nil {
			retErr = errors.Join(retErr, errObservation, err)
		}
	}()
	if res.StatusCode == http.StatusNotFound {
		return errDockerAbsent
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: engine returned HTTP %d", errObservation, res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return errors.Join(errObservation, err)
	}
	if len(data) > maxBody {
		return errObservation
	}
	if err := json.Unmarshal(data, out); err != nil {
		return errors.Join(errObservation, err)
	}
	return nil
}
