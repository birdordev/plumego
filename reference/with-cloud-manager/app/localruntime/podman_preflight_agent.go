package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"with-cloud-manager/app/clients/projecthttp"
)

func (a agent) pollPodmanPreflight(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets := make(PodmanTargets, len(a.config.PodmanResources))
	profiles := make(map[string]PodmanResourceProfile, len(a.config.PodmanResources))
	var configErr error
	for _, path := range a.config.PodmanResources {
		profile, err := readPodmanProfile(path)
		if err != nil {
			configErr = errors.Join(configErr, err)
			continue
		}
		if _, duplicate := profiles[profile.Name]; duplicate {
			return errors.Join(configErr, ErrConflict)
		}
		options, err := profile.preflightTargets()
		if err != nil {
			return errors.Join(configErr, err)
		}
		profiles[profile.Name], targets[profile.Name] = profile, options
	}
	body, err := json.Marshal(targets)
	if err != nil {
		return errors.Join(configErr, err)
	}
	var response bytes.Buffer
	req := projecthttp.Request{Target: a.target.JoinPath("podman-preflight-claim"), Method: http.MethodPost, Status: http.StatusOK, Body: body}
	if err := projecthttp.Run(ctx, req, token, nil, &response, a.transport); err != nil {
		return errors.Join(configErr, err)
	}
	var claim podmanPreflightClaim
	if err := json.Unmarshal(response.Bytes(), &claim); err != nil {
		return errors.Join(configErr, err)
	}
	if claim.Work == nil {
		if claim.Lease != "" {
			return errors.Join(configErr, errObservation)
		}
		return configErr
	}
	work := *claim.Work
	if !work.valid() || !validPodmanPreflightLease(claim.Lease) || !work.matches(targets) {
		return errors.Join(configErr, errObservation)
	}
	receipt := podmanPreflightReceipt{Lease: claim.Lease, Status: "unavailable"}
	receipt.Plan, err = preparePodmanPreflight(ctx, work, profiles[work.Profile])
	if err == nil {
		receipt.Status = "ready"
	} else if errors.Is(err, ErrConflict) || errors.Is(err, ErrMissing) {
		receipt.Status = "ineligible"
	}
	body, encodeErr := json.Marshal(receipt)
	if encodeErr != nil {
		return errors.Join(configErr, err, encodeErr)
	}
	req = projecthttp.Request{Target: a.target.JoinPath("podman-preflights", work.ID, "receipt"),
		Method: http.MethodPut, Status: http.StatusOK, Body: body}
	return errors.Join(configErr, err, projecthttp.Run(ctx, req, token, nil, io.Discard, a.transport))
}

func preparePodmanPreflight(ctx context.Context, work PodmanPreflightInput, profile PodmanResourceProfile) (*OperationPlan, error) {
	options, err := profile.preflightTargets()
	if err != nil {
		return nil, err
	}
	if profile.Name != work.Profile || !work.matches(PodmanTargets{profile.Name: options}) {
		return nil, ErrConflict
	}
	engine, err := profile.connect()
	if err != nil {
		return nil, err
	}
	defer engine.close()
	plan, err := engine.preflight(ctx, work.Action, work.Resource)
	if err != nil {
		return nil, err
	}
	return &plan, nil
}
