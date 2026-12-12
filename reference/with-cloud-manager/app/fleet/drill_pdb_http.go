package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

const pdbRejectionCause = "DisruptionBudget"

type pdbProbeClient struct {
	client *http.Client
	token  string
}

func (p pdbProbeClient) get(ctx context.Context, endpoint *url.URL, out any) error {
	status, data, err := p.request(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("read PDB probe resource: HTTP %d", status)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return errors.New("cannot decode PDB probe resource")
	}
	return nil
}

func (p pdbProbeClient) dryRunEviction(ctx context.Context, endpoint *url.URL, target PDBDrill, current pdbProbeState) (int, string, error) {
	endpoint.RawQuery = url.Values{"dryRun": {"All"}}.Encode()
	data, err := json.Marshal(map[string]any{
		"apiVersion": "policy/v1",
		"kind":       "Eviction",
		"metadata":   map[string]string{"namespace": target.Namespace, "name": target.Pod},
		"deleteOptions": map[string]any{
			"dryRun": []string{"All"},
			"preconditions": map[string]string{
				"uid": current.pod, "resourceVersion": current.podVersion,
			},
		},
	})
	if err != nil {
		return 0, "", err
	}
	code, data, err := p.request(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return code, "", err
	}
	var response struct {
		Version string `json:"apiVersion"`
		Kind    string `json:"kind"`
		Status  string `json:"status"`
		Reason  string `json:"reason"`
		Code    int    `json:"code"`
		Details struct {
			Causes []struct {
				Reason string `json:"reason"`
			} `json:"causes"`
		} `json:"details"`
	}
	if json.Unmarshal(data, &response) != nil || response.Version != "v1" || response.Kind != "Status" {
		return code, "", fmt.Errorf("invalid Kubernetes eviction dry-run response: HTTP %d", code)
	}
	if current.allowed == 1 && (code == http.StatusOK || code == http.StatusCreated) &&
		response.Status == "Success" && (response.Code == 0 || response.Code == http.StatusOK || response.Code == http.StatusCreated) {
		return code, "", nil
	}
	if current.allowed == 0 && code == http.StatusTooManyRequests && response.Code == code &&
		response.Status == "Failure" && response.Reason == "TooManyRequests" {
		for _, cause := range response.Details.Causes {
			if cause.Reason == pdbRejectionCause {
				return code, pdbRejectionCause, nil
			}
		}
	}
	return code, "", fmt.Errorf("Kubernetes eviction dry-run did not confirm the observed PDB: HTTP %d", code)
}

func (p pdbProbeClient) request(ctx context.Context, method string, endpoint *url.URL, body io.Reader) (status int, data []byte, retErr error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		return 0, nil, errors.New("cannot construct PDB probe request")
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := p.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil, ctx.Err()
		}
		return 0, nil, errors.New("PDB probe request failed")
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			retErr = errors.Join(retErr, errors.New("cannot close PDB probe response"))
		}
	}()
	const maxResponse = 128 << 10
	data, err = io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
	if err != nil || len(data) > maxResponse {
		return response.StatusCode, nil, errors.New("cannot read PDB probe response")
	}
	return response.StatusCode, data, nil
}
