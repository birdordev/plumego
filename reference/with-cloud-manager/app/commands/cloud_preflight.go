package commands

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

const maxPreflightObjects = 100_000

var errPreflightBudget = errors.New("cloud preflight request budget exhausted")

type cloudPreflightCase struct {
	Name             string        `json:"name"`
	Provider         string        `json:"provider"`
	ExpectedIdentity string        `json:"expected_identity"`
	Region           string        `json:"region"`
	Kind             provider.Kind `json:"kind"`
	MinimumObjects   *int          `json:"minimum_objects"`
	MaxRequests      int           `json:"max_requests"`
}

type cloudPreflightResult struct {
	Name           string        `json:"name"`
	Provider       string        `json:"provider"`
	Region         string        `json:"region"`
	Kind           provider.Kind `json:"kind"`
	Requests       int           `json:"requests"`
	MaxRequests    int           `json:"max_requests"`
	Pages          int           `json:"pages"`
	Objects        int           `json:"objects"`
	MinimumObjects int           `json:"minimum_objects"`
	Completed      bool          `json:"completed"`
	Passed         bool          `json:"passed"`
	Issue          string        `json:"issue,omitempty"`
}

type cloudPreflightReport struct {
	Version        int                    `json:"version"`
	ManifestSHA256 string                 `json:"manifest_sha256"`
	BuildRevision  string                 `json:"build_revision,omitempty"`
	StartedAt      time.Time              `json:"started_at"`
	FinishedAt     time.Time              `json:"finished_at"`
	Cases          []cloudPreflightResult `json:"cases"`
	Passed         bool                   `json:"passed"`
}

// RunCloudPreflight 使用现有三云适配器验证批准的只读盘点范围。
func RunCloudPreflight(parent context.Context, getenv func(string) string, input io.Reader, output io.Writer, transport http.RoundTripper) error {
	const limit = 64 << 10
	if input == nil {
		return errors.New("cloud preflight manifest is required on standard input")
	}
	payload, err := io.ReadAll(io.LimitReader(input, limit+1))
	if err != nil || len(payload) > limit {
		return errors.New("cannot read bounded cloud preflight manifest")
	}
	cases, err := readCloudPreflightCases(payload)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 9*time.Minute)
	defer cancel()
	report := cloudPreflightReport{Version: 1, ManifestSHA256: releaseSHA256(payload), BuildRevision: models.CurrentBuildRevision(),
		StartedAt: time.Now().UTC(), Cases: make([]cloudPreflightResult, 0, len(cases)), Passed: true}
	for _, entry := range cases {
		result := checkCloudPreflight(ctx, getenv, entry, transport)
		report.Cases = append(report.Cases, result)
		report.Passed = report.Passed && result.Passed
	}
	report.FinishedAt = time.Now().UTC()
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return err
	}
	if !report.Passed {
		return errors.New("cloud preflight did not pass")
	}
	return nil
}

func readCloudPreflightCases(payload []byte) ([]cloudPreflightCase, error) {
	var manifest struct {
		Version int                  `json:"version"`
		Cases   []cloudPreflightCase `json:"cases"`
	}
	invalid := errors.New("invalid cloud preflight manifest")
	if !decodeUniqueObject(payload, &manifest, true) || manifest.Version != 1 || len(manifest.Cases) == 0 || len(manifest.Cases) > 64 {
		return nil, invalid
	}
	names := make(map[string]bool, len(manifest.Cases))
	scopes := make(map[[3]string]bool, len(manifest.Cases))
	for _, c := range manifest.Cases {
		scope := [3]string{c.Provider, c.Region, string(c.Kind)}
		global := c.Kind == provider.DNSZone || c.Kind == provider.ObjectBucket
		if preflightProfileEnv(c.Provider) == "" || !models.ValidRequestSegment(c.Name) || !models.ValidRequestSegment(c.Region) ||
			!releaseIdentifier(c.ExpectedIdentity) || !c.Kind.Valid() || c.Kind == provider.Region || c.Kind == provider.BareMetal ||
			global != (c.Region == provider.DNSGlobalScope) || c.MaxRequests < 2 || c.MaxRequests > 256 ||
			c.MinimumObjects == nil || *c.MinimumObjects < 0 || *c.MinimumObjects > maxPreflightObjects ||
			names[c.Name] || scopes[scope] {
			return nil, invalid
		}
		names[c.Name], scopes[scope] = true, true
	}
	return manifest.Cases, nil
}

func preflightProfileEnv(vendor string) string {
	switch vendor {
	case provider.TencentCVM:
		_, env := cloud.PublicCloudCommand("verify-tencent")
		return env
	case provider.AlibabaECS:
		_, env := cloud.PublicCloudCommand("verify-alibaba")
		return env
	case provider.HuaweiECS:
		_, env := cloud.PublicCloudCommand("verify-huawei")
		return env
	default:
		return ""
	}
}

func checkCloudPreflight(ctx context.Context, getenv func(string) string, c cloudPreflightCase, transport http.RoundTripper) cloudPreflightResult {
	result := cloudPreflightResult{Name: c.Name, Provider: c.Provider, Region: c.Region, Kind: c.Kind,
		MaxRequests: c.MaxRequests, MinimumObjects: *c.MinimumObjects}
	if err := ctx.Err(); err != nil {
		result.Issue = preflightIssue(err)
		return result
	}
	var profile cloud.PublicCloudProfile
	if err := cloud.LoadPrivateProfile(getenv(preflightProfileEnv(c.Provider)), &profile); err != nil {
		result.Issue = "profile_unavailable"
		return result
	}
	expected := profile.AccountID
	if c.Provider == provider.HuaweiECS {
		expected += ":" + profile.ProjectID
	}
	if expected != c.ExpectedIdentity || (c.Region != provider.DNSGlobalScope && !slices.Contains(profile.Regions, c.Region)) {
		result.Issue = "profile_scope_mismatch"
		return result
	}
	client, err := publiccloud.ConnectWithReadBudget(ctx, c.Provider, profile.Config, transport, func(callCtx context.Context, _ bool) error {
		if err := callCtx.Err(); err != nil {
			return err
		}
		if result.Requests >= c.MaxRequests {
			return errPreflightBudget
		}
		result.Requests++
		return nil
	})
	if err != nil {
		result.Issue = preflightIssue(err)
		return result
	}
	scope := provider.Scope{Provider: c.Provider, RemoteIdentity: c.ExpectedIdentity, Region: c.Region, Kind: c.Kind}
	result.Issue = scanCloudPreflight(ctx, client, scope, &result)
	if result.Issue == "" && result.Objects < *c.MinimumObjects {
		result.Issue = "minimum_objects_not_met"
	}
	result.Passed = result.Completed && result.Issue == ""
	return result
}

func scanCloudPreflight(ctx context.Context, source provider.Discovery, scope provider.Scope, result *cloudPreflightResult) string {
	objects := make(map[[sha256.Size]byte]struct{})
	cursors := make(map[[sha256.Size]byte]struct{})
	for cursor := ""; ; {
		if err := ctx.Err(); err != nil {
			return preflightIssue(err)
		}
		page, err := source.Discover(ctx, scope, cursor)
		if err != nil {
			return preflightIssue(err)
		}
		if err := page.Validate(cursor); err != nil {
			return preflightIssue(err)
		}
		result.Pages++
		for _, item := range page.Objects {
			objects[sha256.Sum256([]byte(item.ID))] = struct{}{}
		}
		result.Objects = len(objects)
		if result.Objects > maxPreflightObjects {
			return "object_limit_exceeded"
		}
		if page.Next == "" {
			result.Completed = true
			return ""
		}
		next := sha256.Sum256([]byte(page.Next))
		if _, exists := cursors[next]; exists {
			return "cursor_not_advanced"
		}
		cursors[next] = struct{}{}
		cursor = page.Next
	}
}

func preflightIssue(err error) string {
	switch {
	case errors.Is(err, errPreflightBudget):
		return "request_budget_exhausted"
	case errors.Is(err, provider.ErrInventoryCursorLoop):
		return "cursor_not_advanced"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "preflight_interrupted"
	}
	var failure *provider.Failure
	if errors.As(err, &failure) {
		return string(failure.Kind)
	}
	return "provider_call_failed"
}
