package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/app/delivery"
)

type composeVersionProbe struct {
	service, path, version string
	port                   int
}

// 探针来自纳入审批摘要的解析后配置。限制到一个明确发布在回环地址的服务。
type composeProbeService struct {
	Labels map[string]json.RawMessage
	Ports  json.RawMessage
}

func composeVersionProbeFrom(services map[string]composeProbeService) (*composeVersionProbe, error) {
	var probe *composeVersionProbe
	for name, service := range services {
		label, enabled := service.Labels[delivery.ComposeVersionProbeLabel]
		if !enabled {
			continue
		}
		var value string
		var ports []struct {
			HostIP              string `json:"host_ip"`
			Protocol, Published string
		}
		if err := json.Unmarshal(label, &value); err != nil {
			return nil, errors.Join(errComposePlan, err)
		}
		if err := json.Unmarshal(service.Ports, &ports); err != nil {
			return nil, errors.Join(errComposePlan, err)
		}
		version, path, ok := strings.Cut(value, ":")
		if !ok || probe != nil || len(ports) != 1 || !delivery.ValidComposeVersionProbe(path, version) {
			return nil, errComposePlan
		}
		binding := ports[0]
		port, err := strconv.Atoi(binding.Published)
		if err != nil || port < 1024 || port > 65535 || strconv.Itoa(port) != binding.Published || binding.HostIP != "127.0.0.1" || binding.Protocol != "tcp" {
			return nil, errors.Join(errComposePlan, err)
		}
		probe = &composeVersionProbe{service: name, path: path, version: version, port: port}
	}
	return probe, nil
}

func (p composeVersionProbe) verify(ctx context.Context, client *http.Client, container composeContainer, before composeContainerInspection) error {
	label := p.version + ":" + p.path
	if before.State.StartedAt == "" || before.Config.Labels[delivery.ComposeVersionProbeLabel] != label {
		return ErrConflict
	}
	if err := verifyComposeCatalogPort(ctx, client, container.ID, p.port); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		err := delivery.CheckComposeVersion(ctx, p.port, p.path, p.version)
		if err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return errors.Join(ErrConflict, ctx.Err(), err)
		case <-ticker.C:
		}
	}
	after, err := inspectComposeContainer(ctx, client, container)
	if err != nil || !after.ready() || before.State.StartedAt != after.State.StartedAt || after.Config.Labels[delivery.ComposeVersionProbeLabel] != label {
		return errors.Join(ErrConflict, err)
	}
	return verifyComposeCatalogPort(ctx, client, container.ID, p.port)
}
