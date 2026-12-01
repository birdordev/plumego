package commands

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/cmdb"
)

type assetCapacityExportRunner struct {
	manifest *assetCapacityExportManifest
	revision string
	client   *http.Client
	primary  assetCapacityExportTarget
	peer     assetCapacityExportTarget
	evidence assetCapacityExportEvidence
}

type assetCapacityExportTarget struct {
	scope cmdb.Project
	token string
	base  *url.URL
}

func prepareCapacityExports(manifest AssetCapacityManifest, base, projectURL *url.URL, token, peerToken string,
	client *http.Client,
) (*assetCapacityExportRunner, error) {
	plan := manifest.ExportPressure
	if plan == nil {
		return nil, nil
	}
	if !projecthttp.ValidToken(peerToken) || subtle.ConstantTimeCompare([]byte(token), []byte(peerToken)) == 1 {
		return nil, errors.New("export capacity requires an independent CLOUD_MANAGER_PEER_API_TOKEN")
	}
	peer := base.JoinPath("v1", "tenants", url.PathEscape(plan.PeerTenant), "projects", url.PathEscape(plan.PeerProject))
	return &assetCapacityExportRunner{
		manifest: plan, revision: manifest.APIRevision, client: client,
		primary: assetCapacityExportTarget{cmdb.Project{Tenant: manifest.Tenant, Project: manifest.Project}, token, projectURL},
		peer:    assetCapacityExportTarget{cmdb.Project{Tenant: plan.PeerTenant, Project: plan.PeerProject}, peerToken, peer},
	}, nil
}

func (r *assetCapacityExportRunner) target(actor string) (target, other assetCapacityExportTarget) {
	if actor == exportPrimary {
		return r.primary, r.peer
	}
	return r.peer, r.primary
}

func (t assetCapacityExportTarget) request(ctx context.Context, method, format, token string) (*http.Request, error) {
	target, media := t.base.JoinPath("assets", models.AssetExportLargePath), "text/csv"
	if format == exportCMDB {
		target, media = t.base.JoinPath("governance", models.CMDBSnapshotPath), cmdb.MediaType
	}
	request, err := http.NewRequestWithContext(ctx, method, target.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", media)
	request.Header.Set("Accept-Encoding", "identity")
	return request, nil
}

func (r *assetCapacityExportRunner) preflight(ctx context.Context) bool {
	passed := true
	for _, probe := range exportCapacityProbes() {
		endpoint, other := r.target(probe.Actor)
		token := endpoint.token
		if probe.Foreign {
			token = other.token
		}
		probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		probe.Status, probe.Revision = r.head(probeCtx, endpoint, probe.Format, token)
		cancel()
		r.evidence.Probes = append(r.evidence.Probes, probe)
		passed = exportCapacityProbePassed(probe, r.revision) && passed
		if ctx.Err() != nil {
			return false
		}
	}
	return passed
}

func (r *assetCapacityExportRunner) head(ctx context.Context, target assetCapacityExportTarget, format, token string) (int, string) {
	request, err := target.request(ctx, http.MethodHead, format, token)
	if err != nil {
		return 0, ""
	}
	response, err := r.client.Do(request)
	if err != nil {
		return 0, ""
	}
	_ = response.Body.Close()
	return response.StatusCode, responseBuildRevision(response.Header)
}

func (r *assetCapacityExportRunner) measure(ctx context.Context, start, until time.Time, load func(context.Context) error) error {
	if r == nil {
		return load(ctx)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.run(ctx, start, until)
	}()
	err := load(ctx)
	if err != nil {
		cancel()
	}
	<-done
	return err
}

func (r *assetCapacityExportRunner) run(ctx context.Context, start, until time.Time) {
	window, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	r.evidence.Attempts = make([]assetCapacityExportAttempt, len(r.manifest.Cases))
	var work sync.WaitGroup
	for i, scenario := range r.manifest.Cases {
		work.Go(func() {
			r.evidence.Attempts[i] = r.attempt(window, start.Add(time.Duration(scenario.OffsetMS)*time.Millisecond), scenario)
		})
	}
	work.Wait()
	r.evidence.ThresholdMet = validCapacityExportEvidence(r.manifest, &r.evidence, start, until, r.revision)
}

func (r *assetCapacityExportRunner) attempt(ctx context.Context, at time.Time, scenario assetCapacityExportCase) (result assetCapacityExportAttempt) {
	result.Name = scenario.Name
	if err := waitForCapacityTime(ctx, at); err != nil {
		result.Issue = "export_window_missed"
		return result
	}
	result.StartedAt = time.Now().UTC()
	defer func() { result.FinishedAt = time.Now().UTC() }()
	target, _ := r.target(scenario.Actor)
	request, err := target.request(ctx, http.MethodGet, scenario.Format, target.token)
	if err != nil {
		result.Issue = "export_request_invalid"
		return result
	}
	response, err := r.client.Do(request)
	if err != nil {
		result.Issue = "export_request_failed"
		return result
	}
	defer func() { _ = response.Body.Close() }()
	result.Status = response.StatusCode
	result.Revision = responseBuildRevision(response.Header)
	if result.Revision != r.revision {
		result.Issue = "export_revision_unverified"
		return result
	}
	if response.StatusCode == http.StatusTooManyRequests {
		if values := response.Header.Values(models.AssetExportAdmission); len(values) == 1 && values[0] == models.AssetExportBusy {
			result.Admission = values[0]
		}
		if values := response.Header.Values("Retry-After"); len(values) == 1 {
			if seconds, err := strconv.ParseUint(values[0], 10, 16); err == nil {
				result.RetryAfterSeconds = int(seconds)
			}
		}
		return result
	}
	if response.StatusCode != http.StatusOK {
		result.Issue = "export_unexpected_status"
		return result
	}
	scope := r.manifest.scope(scenario.Actor)
	var verified cmdb.Summary
	if scenario.Format == exportCSV {
		verified, err = verifyCapacityCSV(response, scope)
	} else {
		verified, err = verifyCapacityCMDB(response, target.scope, scope)
	}
	if err != nil {
		result.Issue = "export_payload_unverified"
		return result
	}
	result.Rows, result.SHA256 = verified.Count, verified.SHA256
	return result
}
