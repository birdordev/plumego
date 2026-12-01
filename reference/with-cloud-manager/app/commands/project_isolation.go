package commands

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"time"

	"github.com/birdordev/plumego/contract"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
)

const (
	isolationBodyLimit            = 1 << 20
	projectIsolationManifestLimit = 16 << 10
)

type projectIsolationManifest struct {
	Version     int                     `json:"version"`
	APIBase     string                  `json:"api_base"`
	APIRevision string                  `json:"api_revision,omitempty"`
	Targets     []projectIsolationScope `json:"targets"`
}

type projectIsolationScope struct {
	Tenant       string `json:"tenant"`
	Project      string `json:"project"`
	Account      string `json:"account"`
	Region       string `json:"region"`
	Instance     string `json:"instance"`
	Operation    string `json:"operation"`
	Batch        string `json:"batch"`
	ConsoleGrant string `json:"console_grant"`
}

func (s projectIsolationScope) valid() bool {
	for _, field := range [...]string{s.Tenant, s.Project, s.Account, s.Region, s.Instance, s.Operation, s.Batch, s.ConsoleGrant} {
		if !releaseIdentifier(field) {
			return false
		}
	}
	return true
}

type projectIsolationResult struct {
	Tenant      string `json:"tenant"`
	Project     string `json:"project"`
	Surface     string `json:"surface"`
	Probe       string `json:"probe"`
	APIRevision string `json:"api_revision,omitempty"`
	Status      int    `json:"status,omitempty"`
	Passed      bool   `json:"passed"`
	Issue       string `json:"issue,omitempty"`
}

type projectIsolationReport struct {
	Results        []projectIsolationResult `json:"results"`
	APIBase        string                   `json:"api_base"`
	APIRevision    string                   `json:"api_revision,omitempty"`
	ManifestSHA256 string                   `json:"manifest_sha256"`
	StartedAt      time.Time                `json:"started_at"`
	FinishedAt     time.Time                `json:"finished_at"`
	Version        int                      `json:"version"`
	Passed         bool                     `json:"passed"`
}

func RunProjectIsolation(ctx context.Context, args []string, address, token, peerToken string, input io.Reader, output io.Writer, transport http.RoundTripper) error {
	if len(args) != 0 || !projecthttp.ValidToken(token) || !projecthttp.ValidToken(peerToken) ||
		subtle.ConstantTimeCompare([]byte(token), []byte(peerToken)) == 1 {
		return errors.New("verify-project-isolation requires two distinct API tokens and a manifest on standard input")
	}
	base, err := projecthttp.BaseURL(address)
	if err != nil {
		return err
	}
	raw, err := projecthttp.ReadInput(input, projectIsolationManifestLimit)
	manifest, valid := readProjectIsolationManifest(raw, base)
	if err != nil || !valid {
		return errors.New("invalid project isolation manifest or mismatched API base")
	}
	tokens := [...]string{token, peerToken}
	report := projectIsolationReport{APIBase: base.String(), APIRevision: manifest.APIRevision,
		ManifestSHA256: releaseSHA256(raw), Version: 1, Passed: true, StartedAt: time.Now().UTC()}
	client := projecthttp.NewClient(transport)
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	for probe := range projectIsolationProbes(base, manifest) {
		report.add(runIsolationProbe(ctx, client, probe, tokens[probe.tokenIndex], manifest.APIRevision))
	}
	report.FinishedAt = time.Now().UTC()
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return err
	}
	if !report.Passed {
		return errors.New("project isolation was not demonstrated")
	}
	return nil
}

func readProjectIsolationManifest(raw []byte, base *url.URL) (projectIsolationManifest, bool) {
	var manifest projectIsolationManifest
	valid := models.DecodeUniqueJSONObject(raw, &manifest, true) && manifest.Version == 1 &&
		(manifest.APIRevision == "" || models.ValidBuildRevision(manifest.APIRevision)) &&
		matchesCapacityBase(manifest.APIBase, base) && len(manifest.Targets) == 2 &&
		manifest.Targets[0].valid() && manifest.Targets[1].valid() && distinctIsolationTargets(manifest.Targets[0], manifest.Targets[1])
	return manifest, valid
}

func distinctIsolationTargets(a, b projectIsolationScope) bool {
	return a.Tenant != b.Tenant && a.Instance != b.Instance && a.Operation != b.Operation &&
		a.Batch != b.Batch && a.ConsoleGrant != b.ConsoleGrant
}

func (r *projectIsolationReport) add(check projectIsolationResult) {
	r.Passed = r.Passed && check.Passed
	r.Results = append(r.Results, check)
}

type projectIsolationCheck struct {
	name, media string
	target      *url.URL
	member      bool
	verify      func(io.Reader) bool
}

func runIsolationProbe(ctx context.Context, client *http.Client, probe projectIsolationProbe, token, expectedRevision string) projectIsolationResult {
	check := probe.check
	result := projectIsolationResult{Tenant: probe.scope.Tenant, Project: probe.scope.Project, Surface: check.name, Probe: probe.kind}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, check.target.String(), nil)
	if err != nil {
		result.Issue = "invalid_request"
		return result
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", check.media+", application/json")
	response, err := client.Do(request)
	if err != nil {
		result.Issue = "request_failed"
		return result
	}
	defer func() { _ = response.Body.Close() }()
	result.Status = response.StatusCode
	if expectedRevision != "" {
		result.APIRevision = responseBuildRevision(response.Header)
		if result.APIRevision != expectedRevision {
			result.Issue = "api_revision_unverified"
			return result
		}
	}
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if probe.kind == isolationOwn {
		result.Passed = response.StatusCode == probe.status && err == nil && media == check.media && check.verify(response.Body)
		if !result.Passed {
			result.Issue = "witness_not_verified"
		}
	} else {
		result.Passed = response.StatusCode == probe.status && err == nil && media == "application/json" && isolationForbidden(response.Body)
		if !result.Passed {
			result.Issue = "isolation_not_verified"
		}
	}
	return result
}

func isolationForbidden(body io.Reader) bool {
	var envelope struct {
		Error struct {
			Code     string `json:"code"`
			Message  string `json:"message"`
			Category string `json:"category"`
			Type     string `json:"type"`
		} `json:"error"`
		RequestID string `json:"request_id"`
	}
	raw, err := io.ReadAll(io.LimitReader(body, 4097))
	if err != nil || len(raw) > 4096 || !models.DecodeUniqueJSONObject(raw, &envelope, true) ||
		envelope.Error.Code != contract.CodeForbidden || envelope.Error.Type != string(contract.TypeForbidden) || envelope.Error.Category != string(contract.CategoryAuth) {
		return false
	}
	switch envelope.Error.Message {
	case "account or project access is unavailable", "project access is unavailable", "project or resource access is unavailable", "forbidden":
		return true
	default:
		return false
	}
}
