package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

const HybridCapacityUsage = "verify-hybrid-capacity TENANT PROJECT"

type hybridManifest struct {
	Tenant   string       `json:"tenant"`
	Project  string       `json:"project"`
	Revision string       `json:"api_revision,omitempty"`
	Rate     int          `json:"checks_per_second"`
	Seconds  int          `json:"duration_seconds"`
	Workers  int          `json:"workers"`
	P95MS    int          `json:"maximum_p95_ms"`
	Cases    []hybridCase `json:"cases"`
	Joint    *hybridJoint `json:"joint_site,omitempty"`
}

type hybridCase struct {
	SystemUUID      string `json:"system_uuid,omitempty"`
	Name            string `json:"name"`
	Source          string `json:"source"`
	Account         string `json:"account,omitempty"`
	Region          string `json:"region,omitempty"`
	Connector       string `json:"connector,omitempty"`
	ResourceKind    string `json:"resource_kind,omitempty"`
	Provider        string `json:"provider,omitempty"`
	MinItems        int    `json:"minimum_items"`
	MinMeasured     int    `json:"minimum_measured,omitempty"`
	MinCPUMilli     int64  `json:"minimum_cpu_milli,omitempty"`
	MinMemoryBytes  int64  `json:"minimum_memory_bytes,omitempty,string"`
	MinStorageBytes uint64 `json:"minimum_storage_bytes,omitempty,string"`
	MaxAgeSeconds   int    `json:"maximum_age_seconds"`
}

type hybridReading struct {
	RosterSHA256      string    `json:"node_roster_sha256,omitempty"`
	Items             int       `json:"items"`
	Measured          int       `json:"measured"`
	CPUMilli          int64     `json:"cpu_milli,omitempty"`
	MemoryBytes       int64     `json:"memory_bytes,omitempty,string"`
	StorageBytes      uint64    `json:"storage_bytes,omitempty,string"`
	OldestObservation time.Time `json:"oldest_observation,omitzero"`
	OldestMeasurement time.Time `json:"oldest_measurement,omitzero"`
	MaxCPUPercent     *float64  `json:"maximum_cpu_percent,omitempty"`
	MaxSampleCPUMilli *int64    `json:"maximum_sample_cpu_milli,omitempty"`
	MaxSampleMemory   *int64    `json:"maximum_sample_memory_bytes,omitempty,string"`
}

type hybridEvidence struct {
	Tenant       string                         `json:"tenant"`
	Project      string                         `json:"project"`
	ManifestSHA  string                         `json:"manifest_sha256"`
	Rate         int                            `json:"checks_per_second"`
	Seconds      int                            `json:"duration_seconds"`
	Workers      int                            `json:"workers"`
	P95MS        int                            `json:"maximum_p95_ms"`
	Started      time.Time                      `json:"started_at"`
	Finished     time.Time                      `json:"finished_at"`
	Before       map[string]hybridReading       `json:"before"`
	After        map[string]hybridReading       `json:"after"`
	AfterErrors  map[string]string              `json:"after_errors,omitempty"`
	Load         []assetCapacityOutcome         `json:"load"`
	Revision     *assetCapacityRevisionEvidence `json:"api_revision,omitempty"`
	ThresholdMet bool                           `json:"threshold_met"`
	Joint        *hybridJointEvidence           `json:"joint_site,omitempty"`
}

var errHybridManifest = errors.New("invalid hybrid capacity manifest")
var errHybridThreshold = errors.New("hybrid capacity thresholds were not met")

func ValidHybridCapacityArgs(args []string) bool {
	return len(args) == 2 && models.ValidRequestSegment(args[0]) && models.ValidRequestSegment(args[1])
}

func readHybridManifest(input io.Reader, tenant, project string) (hybridManifest, string, error) {
	var manifest hybridManifest
	raw, err := projecthttp.ReadInput(input, 64<<10)
	if err != nil {
		return manifest, "", err
	}
	if !models.DecodeUniqueJSONObject(raw, &manifest, true) || manifest.Tenant != tenant || manifest.Project != project ||
		manifest.Rate < 1 || manifest.Rate > 500 || manifest.Seconds < 1 || manifest.Seconds > 300 ||
		manifest.Rate*manifest.Seconds > 60000 || manifest.Workers < 1 || manifest.Workers > 64 ||
		manifest.P95MS < 1 || manifest.P95MS > 5000 || len(manifest.Cases) < 2 || len(manifest.Cases) > 32 ||
		len(manifest.Cases) > manifest.Rate*manifest.Seconds || manifest.Revision != "" && !models.ValidBuildRevision(manifest.Revision) {
		return manifest, "", errHybridManifest
	}
	seen := make(map[string]bool, len(manifest.Cases))
	var local, remote bool
	for _, c := range manifest.Cases {
		if seen[c.Name] || !c.valid() {
			return manifest, "", errHybridManifest
		}
		seen[c.Name] = true
		local = local || c.Source == "connector"
		remote = remote || c.Source != "connector"
	}
	if !local || !remote {
		return manifest, "", errHybridManifest
	}
	return manifest, hybridSHA(raw), nil
}

func (c hybridCase) valid() bool {
	if !models.ValidRequestSegment(c.Name) || c.MinItems < 1 || c.MinItems > 1000 ||
		c.MinMeasured < 0 || c.MinMeasured > c.MinItems || c.MaxAgeSeconds < 1 || c.MaxAgeSeconds > 30*3600 ||
		c.MinCPUMilli < 0 || c.MinMemoryBytes < 0 || c.SystemUUID != "" && (!redfish.ValidUUID(c.SystemUUID) || c.SystemUUID != strings.ToLower(c.SystemUUID)) {
		return false
	}
	switch c.Source {
	case "connector":
		switch c.ResourceKind {
		case "linux-host":
			if c.SystemUUID == "" {
				return false
			}
		case "container", "kubernetes-node", "colima-profile", "lima-vm":
		case "docker-engine", localruntime.FleetKind:
			if c.MinMeasured != 0 {
				return false
			}
		default:
			return false
		}
		return models.ValidRequestSegment(c.Connector) && c.Account == "" && c.Region == "" && c.Provider == "" &&
			c.MinItems <= 500 && c.MaxAgeSeconds <= 1800 && (c.ResourceKind == "linux-host" || c.SystemUUID == "")
	case "public-cloud":
		return (c.Provider == provider.TencentCVM || c.Provider == provider.AlibabaECS || c.Provider == provider.HuaweiECS) && c.validRemote() && c.SystemUUID == "" &&
			c.MinMeasured > 0 && c.MinCPUMilli == 0 && c.MinMemoryBytes == 0 && c.MinStorageBytes == 0
	case "redfish":
		return c.Provider == provider.Redfish && c.validRemote() && c.MinMeasured == 0
	default:
		return false
	}
}

func (c hybridCase) validRemote() bool {
	return models.ValidRequestSegment(c.Account) && models.ValidRequestSegment(c.Region) &&
		c.Connector == "" && c.ResourceKind == ""
}

func (r hybridReading) meets(c hybridCase) bool {
	return r.Items >= c.MinItems && r.Measured >= c.MinMeasured && r.CPUMilli >= c.MinCPUMilli &&
		r.MemoryBytes >= c.MinMemoryBytes && r.StorageBytes >= c.MinStorageBytes
}

func RunHybridCapacity(ctx context.Context, args []string, address, token string, input io.Reader, output io.Writer, transport http.RoundTripper) error {
	if !ValidHybridCapacityArgs(args) || !projecthttp.ValidToken(token) {
		return errHybridManifest
	}
	api, err := projecthttp.BaseURL(address)
	if err != nil {
		return err
	}
	manifest, sha, err := readHybridManifest(input, args[0], args[1])
	if err != nil {
		return err
	}
	roster, err := prepareHybridRoster(&manifest)
	if err != nil {
		return err
	}
	projectURL := api.JoinPath("v1", "tenants", url.PathEscape(args[0]), "projects", url.PathEscape(args[1]))
	if transport == nil {
		pool := http.DefaultTransport
		if base, ok := pool.(*http.Transport); ok {
			cloned := base.Clone()
			cloned.MaxIdleConnsPerHost = max(cloned.MaxIdleConnsPerHost, manifest.Workers)
			cloned.MaxIdleConns = max(cloned.MaxIdleConns, manifest.Workers)
			defer cloned.CloseIdleConnections()
			pool = cloned
		}
		transport = pool
	}
	var revision *releaseRevisionTransport
	if manifest.Revision != "" {
		revision = &releaseRevisionTransport{next: transport, expected: manifest.Revision}
		transport = revision
	}
	client := hybridReader{project: projectURL, projectID: args[1], token: token, transport: transport, roster: roster}
	report := hybridEvidence{Tenant: args[0], Project: args[1], ManifestSHA: sha, Rate: manifest.Rate, Seconds: manifest.Seconds, Workers: manifest.Workers, P95MS: manifest.P95MS, Started: time.Now().UTC(),
		Before: make(map[string]hybridReading), After: make(map[string]hybridReading), Load: make([]assetCapacityOutcome, len(manifest.Cases))}
	if roster != nil {
		report.Joint = &hybridJointEvidence{PlanSHA256: roster.planSHA, Nodes: len(roster.nodes)}
	}
	before := true
	for index, scenario := range manifest.Cases {
		report.Load[index].Name = scenario.Name
		reading, err := client.check(ctx, scenario)
		report.Before[scenario.Name] = reading
		if err != nil {
			report.Load[index].PreflightError = err.Error()
			before = false
		}
	}
	if roster != nil && before {
		fleetSHA := report.Before[roster.caseFleet].RosterSHA256
		if fleetSHA == "" || fleetSHA != report.Before[roster.caseNodes].RosterSHA256 {
			report.Joint.Issue = "node_roster_mismatch"
			before = false
		} else {
			report.Joint.RosterSHA256 = fleetSHA
			client.approvedRoster = fleetSHA
		}
	}
	var loadErr error
	if before {
		limit := time.Duration(manifest.P95MS) * time.Millisecond
		plan := AssetArrivalPlan(manifest.Seconds, manifest.Rate, manifest.Workers, limit)
		results, err := DriveAssetArrivals(ctx, time.Now(), plan, func(ctx context.Context, i int, at time.Time) error {
			ctx, cancel := context.WithDeadline(ctx, at.Add(10*time.Second))
			defer cancel()
			_, err := client.check(ctx, manifest.Cases[i%len(manifest.Cases)])
			return err
		})
		if err != nil {
			loadErr = fmt.Errorf("hybrid load interrupted: %w", err)
		}
		met := summarizeAssetCapacity(results, report.Load, limit) && err == nil
		if err != nil && report.Joint != nil {
			report.Joint.Issue = "load_interrupted"
		}
		for _, scenario := range manifest.Cases {
			reading, err := client.check(ctx, scenario)
			report.After[scenario.Name] = reading
			if err != nil {
				if report.AfterErrors == nil {
					report.AfterErrors = make(map[string]string)
				}
				report.AfterErrors[scenario.Name] = err.Error()
				met = false
			}
		}
		report.ThresholdMet = met
	}
	if revision != nil {
		report.Revision = &assetCapacityRevisionEvidence{Revision: revision.expected,
			Matched: revision.matched.Load(), Unverified: revision.rejected.Load()}
		report.ThresholdMet = report.ThresholdMet && revision.verified()
	}
	report.Finished = time.Now().UTC()
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return errors.Join(err, loadErr)
	}
	if !report.ThresholdMet {
		return errors.Join(errHybridThreshold, loadErr)
	}
	return nil
}

type hybridReader struct {
	project        *url.URL
	projectID      string
	token          string
	transport      http.RoundTripper
	roster         *hybridRoster
	approvedRoster string
}

func (r hybridReader) get(ctx context.Context, target *url.URL, output any) error {
	var raw bytes.Buffer
	err := projecthttp.Run(ctx, projecthttp.Request{Target: target, Method: http.MethodGet, Status: http.StatusOK,
		ResponseLimit: 4 << 20}, r.token, nil, &raw, r.transport)
	if err != nil {
		return fmt.Errorf("hybrid evidence request: %w", err)
	}
	if err := json.Unmarshal(raw.Bytes(), output); err != nil {
		return errors.New("invalid hybrid evidence response")
	}
	return nil
}
