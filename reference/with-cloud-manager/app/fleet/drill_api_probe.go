package fleet

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/internal/provider/redfish"
)

const probeNamespacePath = "/api/v1/namespaces/kube-system"

type DrillAPIProbe struct {
	Endpoint   string    `json:"endpoint"`
	AuditID    string    `json:"audit_id"`
	Backend    string    `json:"backend"`
	BackendUID string    `json:"backend_uid"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	AuditedAt  time.Time `json:"audited_at"`
}

func (s Station) CaptureAPIProbe(ctx context.Context, sample DrillSample, caFile, tokenFile string) (DrillAPIProbe, error) {
	if s.Remote == nil || sample.PlanSHA != s.Plan.digest() || sample.Observation.Site != s.Plan.Site || !sample.Observation.APIReady ||
		!labelPattern.MatchString(sample.ClusterUID) || len(s.Plan.Nodes) < 3 || len(sample.Observation.Nodes) != len(s.Plan.Nodes) {
		return DrillAPIProbe{}, errors.New("fleet observation must establish cluster identity before API probe")
	}
	client, token, err := loadDrillProbeClient(caFile, tokenFile)
	if err != nil {
		return DrillAPIProbe{}, err
	}
	defer client.CloseIdleConnections()
	probe, err := readAPIProbe(ctx, client, s.Plan.Endpoint, sample.ClusterUID, token)
	if err != nil {
		return probe, err
	}
	return s.bindProbeBackend(ctx, sample, probe)
}

func loadDrillProbeClient(caFile, tokenFile string) (*http.Client, string, error) {
	ca, err := privateFile(caFile, 64<<10)
	if err != nil {
		return nil, "", fmt.Errorf("read probe CA: %w", err)
	}
	credential, err := privateFile(tokenFile, 4096)
	if err != nil {
		return nil, "", fmt.Errorf("read probe token: %w", err)
	}
	token := strings.TrimSpace(string(credential))
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) || !projecthttp.ValidToken(token) {
		return nil, "", errors.New("probe requires a valid CA and bearer token")
	}
	transport := &http.Transport{
		TLSClientConfig:   &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		DisableKeepAlives: true,
	}
	client := projecthttp.NewClient(transport)
	client.Timeout = 10 * time.Second
	return client, token, nil
}

type drillNamespace struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name string `json:"name"`
		UID  string `json:"uid"`
	} `json:"metadata"`
}

func readAPIProbe(ctx context.Context, client *http.Client, endpoint, clusterUID, token string) (probe DrillAPIProbe, retErr error) {
	probe.Endpoint = endpoint
	base, err := projecthttp.BaseURL(endpoint)
	if err != nil || base.Scheme != "https" || base.Path != "" {
		return probe, errors.New("API probe requires a fixed HTTPS endpoint")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.JoinPath(probeNamespacePath).String(), nil)
	if err != nil {
		return probe, errors.New("cannot construct fixed API probe")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Accept", "application/json")
	probe.StartedAt = time.Now().UTC()
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return probe, ctx.Err()
		}
		return probe, errors.New("fixed API probe request failed")
	}
	defer func() {
		if err := res.Body.Close(); err != nil {
			retErr = errors.Join(retErr, errors.New("cannot close fixed API probe response"))
		}
	}()
	if res.StatusCode != http.StatusOK {
		return probe, fmt.Errorf("fixed API probe returned HTTP %d", res.StatusCode)
	}
	ids := res.Header.Values("Audit-ID")
	if len(ids) != 1 || !redfish.ValidUUID(ids[0]) {
		return probe, errors.New("fixed API probe did not return a unique audit ID")
	}
	var document drillNamespace
	const maxNamespace = 64 << 10
	data, err := io.ReadAll(io.LimitReader(res.Body, maxNamespace+1))
	if err != nil || len(data) > maxNamespace {
		return probe, errors.New("cannot read fixed API probe response")
	}
	probe.FinishedAt = time.Now().UTC()
	if json.Unmarshal(data, &document) != nil || document.Kind != "Namespace" ||
		document.Metadata.Name != "kube-system" || document.Metadata.UID != clusterUID {
		return probe, errors.New("fixed API probe returned a different cluster identity")
	}
	probe.AuditID = ids[0]
	return probe, nil
}
