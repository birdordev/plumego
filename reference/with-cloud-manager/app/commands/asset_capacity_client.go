package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
)

type AssetCapacityEvidence struct {
	APIBase             string                           `json:"api_base"`
	Tenant              string                           `json:"tenant"`
	Project             string                           `json:"project"`
	ManifestSHA256      string                           `json:"manifest_sha256"`
	Rate                int                              `json:"requests_per_second"`
	DurationSeconds     int                              `json:"duration_seconds"`
	Workers             int                              `json:"workers"`
	QueueLimit          int                              `json:"queue_limit"`
	MaxP95MS            int                              `json:"maximum_p95_ms"`
	StartedAt           *time.Time                       `json:"started_at,omitempty"`
	FinishedAt          time.Time                        `json:"finished_at"`
	Cases               []assetCapacityOutcome           `json:"cases"`
	Inventory           *assetCapacityInventoryEvidence  `json:"inventory,omitempty"`
	Operations          *assetCapacityOperationsEvidence `json:"operations,omitempty"`
	ExportPressure      *assetCapacityExportEvidence     `json:"export_pressure,omitempty"`
	APIRevisionEvidence *assetCapacityRevisionEvidence   `json:"api_revision_evidence,omitempty"`
	ThresholdMet        bool                             `json:"threshold_met"`
}

type assetCapacityRevisionEvidence struct {
	Revision   string `json:"revision"`
	Matched    int64  `json:"matched_responses"`
	Unverified int64  `json:"unverified_responses"`
}

type assetCapacityOutcome struct {
	Name           string  `json:"name"`
	Scheduled      int     `json:"scheduled"`
	Succeeded      int     `json:"succeeded"`
	Failed         int     `json:"failed"`
	Dropped        int     `json:"dropped"`
	P95MS          float64 `json:"p95_ms,omitempty"`
	PreflightError string  `json:"preflight_error,omitempty"`
	FirstFailure   string  `json:"first_failure,omitempty"`
}

func RunAssetCapacityClient(ctx context.Context, args []string, address, token, peerToken string,
	input io.Reader, output io.Writer, transport http.RoundTripper,
) error {
	if len(args) != 2 || !models.ValidRequestSegment(args[0]) || !models.ValidRequestSegment(args[1]) {
		return errors.New(governanceUsage)
	}
	base, err := projecthttp.BaseURL(address)
	if err != nil {
		return err
	}
	project := base.JoinPath("v1", "tenants", url.PathEscape(args[0]), "projects", url.PathEscape(args[1]))
	return runAssetCapacityClient(ctx, base, project, args[0], args[1], token, peerToken, input, output, transport)
}

func runAssetCapacityClient(ctx context.Context, base, projectURL *url.URL, tenant, project, token, peerToken string,
	input io.Reader, output io.Writer, transport http.RoundTripper,
) error {
	if !projecthttp.ValidToken(token) {
		return errors.New("a valid CLOUD_MANAGER_API_TOKEN is required")
	}
	manifest, digest, err := ReadAssetCapacityManifest(input, tenant, project)
	if err != nil {
		return err
	}
	operationEvidence, err := prepareCapacityOperations(manifest.Operations, manifest.DurationSeconds)
	if err != nil {
		return err
	}
	maxP95 := time.Duration(manifest.MaxP95MS) * time.Millisecond
	arrivals := AssetArrivalPlan(manifest.DurationSeconds, manifest.Rate, manifest.Workers, maxP95)
	report := AssetCapacityEvidence{APIBase: base.String(), Tenant: tenant, Project: project, ManifestSHA256: digest, Rate: manifest.Rate,
		DurationSeconds: manifest.DurationSeconds, Workers: manifest.Workers, QueueLimit: arrivals.waiting,
		MaxP95MS: manifest.MaxP95MS, Cases: make([]assetCapacityOutcome, len(manifest.Cases)), Operations: operationEvidence}
	if defaultTransport, ok := http.DefaultTransport.(*http.Transport); transport == nil && ok {
		pool := defaultTransport.Clone()
		pool.MaxIdleConns = max(pool.MaxIdleConns, manifest.Workers)
		pool.MaxIdleConnsPerHost = max(pool.MaxIdleConnsPerHost, manifest.Workers)
		defer pool.CloseIdleConnections()
		transport = pool
	}
	var revisionCheck *releaseRevisionTransport
	if manifest.APIRevision != "" {
		if transport == nil {
			transport = http.DefaultTransport
		}
		revisionCheck = &releaseRevisionTransport{next: transport, expected: manifest.APIRevision}
		transport = revisionCheck
	}
	monitor, err := prepareCapacityInventory(manifest.Inventory, projectURL, tenant, project, token, transport)
	if err != nil {
		return err
	}
	if monitor != nil {
		report.Inventory = &monitor.evidence
	}
	client := projecthttp.NewClient(transport)
	exports, err := prepareCapacityExports(manifest, base, projectURL, token, peerToken, client)
	if err != nil {
		return err
	}
	if exports != nil {
		report.ExportPressure = &exports.evidence
	}
	target := projectURL.JoinPath("assets")
	requests := make([]*http.Request, len(manifest.Cases))
	preflightPassed := true
	for i, scenario := range manifest.Cases {
		request, err := http.NewRequest(http.MethodGet, scenario.target(target).String(), nil)
		if err != nil {
			return errors.New("invalid asset capacity request")
		}
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Accept", "application/json")
		requests[i] = request
		report.Cases[i].Name = scenario.Name
		probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err = measureAssetCapacity(probeCtx, client, request, scenario)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			report.Cases[i].PreflightError = err.Error()
			preflightPassed = false
		}
	}
	if preflightPassed && monitor != nil {
		preflightPassed = monitor.capture(ctx, "before", nil)
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if preflightPassed && exports != nil {
		preflightPassed = exports.preflight(ctx)
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if preflightPassed && operationEvidence != nil && !time.Now().Before(operationEvidence.From) {
		operationEvidence.Issue = "start_missed"
		preflightPassed = false
	}
	if preflightPassed {
		start := time.Now()
		var until time.Time
		if operationEvidence != nil {
			start = operationEvidence.From
			until = operationEvidence.Until
			if err := waitForCapacityTime(ctx, start); err != nil {
				return err
			}
		}
		startedAt := start.UTC()
		report.StartedAt = &startedAt
		var results []assetArrivalResult
		load := func(ctx context.Context) error {
			var err error
			results, err = DriveAssetArrivals(ctx, start, arrivals, func(ctx context.Context, i int, at time.Time) error {
				if operationEvidence != nil && !time.Now().Before(operationEvidence.Until) {
					return errors.New("asset request missed the workload window")
				}
				requestCtx, cancel := context.WithDeadline(ctx, at.Add(10*time.Second))
				defer cancel()
				index := i % len(requests)
				return measureAssetCapacity(requestCtx, client, requests[index], manifest.Cases[index])
			})
			if err != nil || operationEvidence == nil {
				return err
			}
			return waitForCapacityTime(ctx, operationEvidence.Until)
		}
		err := monitor.measure(ctx, until, func() error {
			return exports.measure(ctx, start, start.Add(time.Duration(manifest.DurationSeconds)*time.Second), load)
		})
		if err != nil {
			return err
		}
		report.ThresholdMet = summarizeAssetCapacity(results, report.Cases, maxP95) && (monitor == nil || monitor.evidence.ThresholdMet) &&
			(exports == nil || exports.evidence.ThresholdMet)
		if operationEvidence != nil {
			if err := operationEvidence.collect(ctx, manifest, projectURL, token, transport); err != nil {
				return err
			}
			report.ThresholdMet = report.ThresholdMet && operationEvidence.ThresholdMet
		}
	}
	report.FinishedAt = time.Now().UTC()
	if monitor != nil && operationEvidence != nil {
		monitor.evidence.ThresholdMet = monitor.evidence.ThresholdMet &&
			inventoryCapacityTimeline(monitor.evidence.Rounds, operationEvidence.From, operationEvidence.Until, report.FinishedAt)
		report.ThresholdMet = report.ThresholdMet && monitor.evidence.ThresholdMet
	}
	if revisionCheck != nil {
		report.APIRevisionEvidence = &assetCapacityRevisionEvidence{Revision: revisionCheck.expected,
			Matched: revisionCheck.matched.Load(), Unverified: revisionCheck.rejected.Load()}
		report.ThresholdMet = report.ThresholdMet && revisionCheck.verified()
	}
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return err
	}
	if !report.ThresholdMet {
		return errors.New("asset capacity workload did not meet the release threshold")
	}
	return nil
}

func measureAssetCapacity(ctx context.Context, client *http.Client, request *http.Request, scenario AssetCapacityQueryCase) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	response, err := client.Do(request.WithContext(ctx))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("asset API request failed")
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("asset API returned HTTP %d", response.StatusCode)
	}
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return errors.New("invalid asset API response type")
	}
	limited := io.LimitedReader{R: response.Body, N: (1 << 20) + 1}
	decoder := json.NewDecoder(&limited)
	var envelope struct {
		Data assetCapacityPage `json:"data"`
	}
	if err := decoder.Decode(&envelope); err != nil {
		return errors.New("invalid asset API page")
	}
	if _, err := decoder.Token(); err != io.EOF || limited.N == 0 {
		return errors.New("invalid asset API page")
	}
	return scenario.check(envelope.Data)
}

func summarizeAssetCapacity(results []assetArrivalResult, cases []assetCapacityOutcome, maxP95 time.Duration) bool {
	passed := true
	for offset := range cases {
		scenario := &cases[offset]
		latencies := make([]time.Duration, 0, len(results)/len(cases)+1)
		for i := offset; i < len(results); i += len(cases) {
			result := results[i]
			scenario.Scheduled++
			switch {
			case result.Dropped:
				scenario.Dropped++
			case result.Err != nil:
				scenario.Failed++
				if scenario.FirstFailure == "" {
					scenario.FirstFailure = result.Err.Error()
				}
			default:
				scenario.Succeeded++
				latencies = append(latencies, result.Latency)
			}
		}
		p95 := AssetLatencyP95(latencies)
		scenario.P95MS = float64(p95) / float64(time.Millisecond)
		passed = scenario.Failed == 0 && scenario.Dropped == 0 && p95 > 0 && p95 <= maxP95 && passed
	}
	return passed
}
