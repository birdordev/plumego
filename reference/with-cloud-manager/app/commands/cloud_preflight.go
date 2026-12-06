package commands

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

const (
	maxCloudPreflightManifest = 64 << 10
	maxPreflightObjects       = 100_000
)

var errPreflightBudget = errors.New("cloud preflight request budget exhausted")

type cloudPreflightManifest struct {
	Version int                  `json:"version"`
	Tenant  string               `json:"tenant,omitempty"`
	Project string               `json:"project,omitempty"`
	Cases   []cloudPreflightCase `json:"cases"`
}

type cloudPreflightCase struct {
	Name                     string                           `json:"name"`
	Provider                 string                           `json:"provider"`
	Account                  string                           `json:"account,omitempty"`
	CredentialRef            string                           `json:"credential_ref,omitempty"`
	ExpectedIdentity         string                           `json:"expected_identity"`
	Region                   string                           `json:"region"`
	Kind                     provider.Kind                    `json:"kind"`
	MinimumObjects           *int                             `json:"minimum_objects"`
	MaxRequests              int                              `json:"max_requests"`
	MismatchedCredentialCase string                           `json:"mismatched_credential_case,omitempty"`
	Kubernetes               *kubernetesSitePreflightSpec     `json:"kubernetes,omitempty"`
	RedfishChassis           *redfishChassisPreflightSpec     `json:"redfish_chassis,omitempty"`
	RedfishTemperature       *redfishTemperaturePreflightSpec `json:"redfish_chassis_temperature,omitempty"`
	RedfishMemory            *redfishMemoryPreflightSpec      `json:"redfish_memory,omitempty"`
	RedfishProcessors        *redfishProcessorPreflightSpec   `json:"redfish_processors,omitempty"`
	RedfishStorage           *redfishStoragePreflightSpec     `json:"redfish_storage,omitempty"`
	RedfishNetwork           *redfishNetworkPreflightSpec     `json:"redfish_network,omitempty"`
	RedfishFirmware          *redfishFirmwarePreflightSpec    `json:"redfish_firmware,omitempty"`
}

func (c cloudPreflightCase) profileKey() string {
	if c.CredentialRef != "" {
		return c.CredentialRef
	}
	return c.Provider
}

func (c cloudPreflightCase) requestLimit() int {
	if c.Provider == provider.Redfish &&
		(c.RedfishMemory != nil || c.RedfishProcessors != nil || c.RedfishStorage != nil || c.RedfishNetwork != nil || c.RedfishFirmware != nil) {
		// 逐系统核对硬件集合及成员。
		return 4096
	}
	if c.Provider == provider.KubernetesSite {
		// 覆盖完整命名空间列表、并行订阅和过期版本的重列举。
		return 1024
	}
	return 256
}

type cloudPreflightResult struct {
	Name                string                             `json:"name"`
	Provider            string                             `json:"provider"`
	Region              string                             `json:"region"`
	Kind                provider.Kind                      `json:"kind"`
	Requests            int                                `json:"requests"`
	MaxRequests         int                                `json:"max_requests"`
	Pages               int                                `json:"pages"`
	Objects             int                                `json:"objects"`
	MinimumObjects      int                                `json:"minimum_objects"`
	Completed           bool                               `json:"completed"`
	Passed              bool                               `json:"passed"`
	Issue               string                             `json:"issue,omitempty"`
	CredentialRejection *cloudPreflightCredentialRejection `json:"credential_rejection,omitempty"`
	ProfileRevision     int64                              `json:"profile_credential_revision,omitempty"`
	Kubernetes          *kubernetesSitePreflightResult     `json:"kubernetes,omitempty"`
	RedfishChassis      *redfishChassisPreflightResult     `json:"redfish_chassis,omitempty"`
	RedfishTemperature  *redfishChassisPreflightResult     `json:"redfish_chassis_temperature,omitempty"`
	RedfishMemory       *redfishMemoryPreflightResult      `json:"redfish_memory,omitempty"`
	RedfishProcessors   *redfishProcessorPreflightResult   `json:"redfish_processors,omitempty"`
	RedfishStorage      *redfishStoragePreflightResult     `json:"redfish_storage,omitempty"`
	RedfishNetwork      *redfishNetworkPreflightResult     `json:"redfish_network,omitempty"`
	RedfishFirmware     *redfishFirmwarePreflightResult    `json:"redfish_firmware,omitempty"`
}

type cloudPreflightReport struct {
	Version        int                           `json:"version"`
	ManifestSHA256 string                        `json:"manifest_sha256"`
	BuildRevision  string                        `json:"build_revision,omitempty"`
	StartedAt      time.Time                     `json:"started_at"`
	FinishedAt     time.Time                     `json:"finished_at"`
	Cases          []cloudPreflightResult        `json:"cases"`
	Passed         bool                          `json:"passed"`
	Binding        *cloudPreflightProjectBinding `json:"binding,omitempty"`
	BindingIssue   string                        `json:"binding_issue,omitempty"`
}

// RunCloudPreflight 使用现有厂商适配器验证批准的只读盘点范围。
func RunCloudPreflight(parent context.Context, getenv func(string) string, input io.Reader, output io.Writer, transport http.RoundTripper) error {
	return runCloudPreflight(parent, getenv, input, output, transport, nil)
}

func runCloudPreflight(parent context.Context, getenv func(string) string, input io.Reader, output io.Writer, transport http.RoundTripper,
	project *cloudPreflightBindingSource) error {
	if input == nil {
		return errors.New("cloud preflight manifest is required on standard input")
	}
	payload, err := io.ReadAll(io.LimitReader(input, maxCloudPreflightManifest+1))
	if err != nil || len(payload) > maxCloudPreflightManifest {
		return errors.New("cannot read bounded cloud preflight manifest")
	}
	manifest, err := readCloudPreflightManifest(payload)
	if err != nil {
		return err
	}
	if (manifest.Version == 3) != (project != nil) ||
		(project != nil && (project.scope.Tenant != manifest.Tenant || project.scope.Project != manifest.Project)) {
		return errors.New("cloud preflight manifest does not match the command project scope")
	}
	ctx, cancel := context.WithTimeout(parent, 9*time.Minute)
	defer cancel()
	report := cloudPreflightReport{Version: 1, ManifestSHA256: releaseSHA256(payload), BuildRevision: models.CurrentBuildRevision(),
		StartedAt: time.Now().UTC(), Cases: make([]cloudPreflightResult, 0, len(manifest.Cases)), Passed: true}
	var before identity.CloudAccountBindingSnapshot
	var accounts []string
	if project != nil {
		accounts = manifest.accounts()
		before, err = project.read(ctx, accounts)
		if err != nil || !manifest.matchesAccountBindings(before.Accounts) {
			report.BindingIssue = "account_binding_unverified"
			report.Passed = false
		} else {
			report.StartedAt = before.AsOf
		}
	}
	if report.Passed {
		profiles := loadCloudPreflightProfiles(ctx, manifest, getenv)
		for _, entry := range manifest.Cases {
			selected := profiles[entry.profileKey()]
			if project != nil && selected.issue == "" {
				current := before.Accounts[entry.Account].Revision
				if revision, required := selected.checkedProfileRevision(entry.Provider); required && revision != current {
					selected.issue = "profile_revision_mismatch"
				}
			}
			result := checkCloudPreflight(ctx, selected, entry, transport)
			if result.Passed && project != nil && releaseRequiresPreflightProfileRevision(entry.Provider) {
				result.ProfileRevision, _ = selected.checkedProfileRevision(entry.Provider)
			}
			report.Cases = append(report.Cases, result)
			report.Passed = report.Passed && result.Passed
		}
		if report.Passed {
			report.Passed = verifyCloudPreflightCredentialRejections(ctx, manifest, profiles, report.Cases, transport)
		}
	}
	requiresOwnership := manifest.requiresAccountOwnership()
	if project != nil && (report.Passed || (requiresOwnership && report.BindingIssue == "")) {
		after, err := project.read(ctx, accounts)
		if err == nil {
			report.FinishedAt = after.AsOf
		}
		switch {
		case err != nil || !maps.Equal(before.Accounts, after.Accounts):
			report.BindingIssue = "account_binding_changed"
		case !before.Recovery.Equal(after.Recovery) || after.AsOf.Before(before.AsOf):
			report.BindingIssue = "recovery_binding_changed"
		default:
			if report.Passed {
				report.Binding = makeCloudPreflightProjectBinding(project.scope, before)
			}
		}
		if requiresOwnership && report.BindingIssue != "" {
			report.Cases = report.Cases[:0]
		}
		report.Passed = report.Passed && report.BindingIssue == ""
	}
	if report.FinishedAt.IsZero() {
		report.FinishedAt = time.Now().UTC()
	}
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return err
	}
	if !report.Passed {
		return errors.New("cloud preflight did not pass")
	}
	return nil
}

func readCloudPreflightManifest(payload []byte) (cloudPreflightManifest, error) {
	var manifest cloudPreflightManifest
	invalid := errors.New("invalid cloud preflight manifest")
	if !models.DecodeUniqueJSONObject(payload, &manifest, true) || manifest.Version < 1 || manifest.Version > 3 ||
		len(manifest.Cases) == 0 || len(manifest.Cases) > 64 {
		return cloudPreflightManifest{}, invalid
	}
	if manifest.Version == 3 {
		if !releaseIdentifier(manifest.Tenant) || !releaseIdentifier(manifest.Project) {
			return cloudPreflightManifest{}, invalid
		}
	} else if manifest.Tenant != "" || manifest.Project != "" {
		return cloudPreflightManifest{}, invalid
	}
	casesByName := make(map[string]cloudPreflightCase, len(manifest.Cases))
	scopes := make(map[[3]string]bool, len(manifest.Cases))
	bindings := make(map[string][2]string, len(manifest.Cases))
	accountBindings := make(map[string][3]string, len(manifest.Cases))
	for _, c := range manifest.Cases {
		_, duplicateName := casesByName[c.Name]
		key := c.profileKey()
		scope := [3]string{key, c.Region, string(c.Kind)}
		if manifest.Version == 3 {
			scope[0] = c.Account
			binding := [3]string{c.Provider, c.ExpectedIdentity, c.CredentialRef}
			if previous, exists := accountBindings[c.Account]; !releaseIdentifier(c.Account) || (exists && previous != binding) {
				return cloudPreflightManifest{}, invalid
			}
			accountBindings[c.Account] = binding
		} else if c.Account != "" {
			return cloudPreflightManifest{}, invalid
		}
		global := c.Kind == provider.DNSZone || c.Kind == provider.ObjectBucket
		if !validPreflightProviderScope(c) || !c.validKubernetesScope(manifest.Version) || !c.validRedfishChassisScope(manifest.Version) ||
			!c.validRedfishTemperatureScope(manifest.Version) || !c.validRedfishMemoryScope(manifest.Version) ||
			!c.validRedfishProcessorScope(manifest.Version) || !c.validRedfishStorageScope(manifest.Version) ||
			!c.validRedfishNetworkScope(manifest.Version) || !c.validRedfishFirmwareScope(manifest.Version) ||
			!models.ValidRequestSegment(c.Name) || !models.ValidRequestSegment(c.Region) ||
			!releaseIdentifier(c.ExpectedIdentity) || !c.Kind.Valid() ||
			global != (c.Region == provider.DNSGlobalScope) || c.MaxRequests < 2 || c.MaxRequests > c.requestLimit() ||
			c.MinimumObjects == nil || *c.MinimumObjects < 0 || *c.MinimumObjects > maxPreflightObjects ||
			duplicateName || scopes[scope] {
			return cloudPreflightManifest{}, invalid
		}
		if manifest.Version >= 2 {
			if !identity.ValidCredentialReference(c.CredentialRef) {
				return cloudPreflightManifest{}, invalid
			}
			binding := [2]string{c.Provider, c.ExpectedIdentity}
			if previous, exists := bindings[key]; exists && previous != binding {
				return cloudPreflightManifest{}, invalid
			}
			bindings[key] = binding
		} else if c.CredentialRef != "" {
			return cloudPreflightManifest{}, invalid
		}
		casesByName[c.Name], scopes[scope] = c, true
	}
	for _, c := range manifest.Cases {
		if c.MismatchedCredentialCase == "" {
			continue
		}
		alternate := casesByName[c.MismatchedCredentialCase]
		if manifest.Version != 3 || !priorityPreflightProvider(c.Provider) || alternate.Provider != c.Provider || alternate.Account == c.Account ||
			alternate.ExpectedIdentity == c.ExpectedIdentity || alternate.CredentialRef == c.CredentialRef {
			return cloudPreflightManifest{}, invalid
		}
	}
	return manifest, nil
}

func loadCloudPreflightProfiles(ctx context.Context, manifest cloudPreflightManifest, getenv func(string) string) map[string]preflightProfile {
	profiles := make(map[string]preflightProfile)
	if ctx.Err() != nil {
		return profiles
	}
	var paths map[string]string
	if manifest.Version >= 2 {
		if err := cloud.LoadPrivateProfile(getenv(cloud.ControllerProfilesEnv), &paths); err != nil {
			paths = nil
		}
	}
	for _, entry := range manifest.Cases {
		if ctx.Err() != nil {
			break
		}
		key := entry.profileKey()
		if _, loaded := profiles[key]; loaded {
			continue
		}
		path := paths[key]
		if manifest.Version == 1 {
			path = getenv(preflightProfileEnv(entry.Provider))
		}
		profiles[key] = readPreflightProfile(path, entry)
	}
	return profiles
}

func checkCloudPreflight(ctx context.Context, selected preflightProfile, c cloudPreflightCase, transport http.RoundTripper) cloudPreflightResult {
	result := cloudPreflightResult{Name: c.Name, Provider: c.Provider, Region: c.Region, Kind: c.Kind,
		MaxRequests: c.MaxRequests, MinimumObjects: *c.MinimumObjects}
	if err := ctx.Err(); err != nil {
		result.Issue = preflightIssue(err)
		return result
	}
	if selected.issue != "" {
		result.Issue = selected.issue
		return result
	}
	if !selected.matchesScope(c) {
		result.Issue = "profile_scope_mismatch"
		return result
	}
	budget := preflightRequestBudget{ctx: ctx, max: c.MaxRequests}
	if c.Kubernetes != nil {
		result.Issue = probeKubernetesSitePreflight(ctx, selected.kubernetes, c, &budget, &result)
	} else {
		result.Issue = probeCloudInventoryPreflight(ctx, selected, c, transport, &budget, &result)
	}
	var exhausted bool
	result.Requests, exhausted = budget.finish()
	if exhausted {
		result.Issue = preflightIssue(errPreflightBudget)
	}
	if result.Issue == "" && result.Objects < *c.MinimumObjects {
		result.Issue = "minimum_objects_not_met"
	}
	if result.Issue == "" && !redfishChassisPreflightVerified(c.RedfishChassis, result.RedfishChassis, result.Objects) {
		result.Issue = "minimum_redfish_chassis_coverage_not_met"
	}
	if result.Issue == "" && !redfishTemperaturePreflightVerified(c.RedfishTemperature, result.RedfishTemperature, result.Objects) {
		result.Issue = "minimum_redfish_temperature_coverage_not_met"
	}
	if result.Issue == "" && !redfishMemoryPreflightVerified(c.RedfishMemory, result.RedfishMemory, result.Objects) {
		result.Issue = "redfish_memory_coverage_unverified"
	}
	if result.Issue == "" && !redfishProcessorPreflightVerified(c.RedfishProcessors, result.RedfishProcessors, result.Objects) {
		result.Issue = "redfish_processor_coverage_unverified"
	}
	if result.Issue == "" && !redfishStoragePreflightVerified(c.RedfishStorage, result.RedfishStorage, result.Objects) {
		result.Issue = "redfish_storage_coverage_unverified"
	}
	if result.Issue == "" && !redfishNetworkPreflightVerified(c.RedfishNetwork, result.RedfishNetwork, result.Objects) {
		result.Issue = "redfish_network_coverage_unverified"
	}
	if result.Issue == "" && !redfishFirmwarePreflightVerified(c.RedfishFirmware, result.RedfishFirmware, result.Objects) {
		result.Issue = "redfish_firmware_versions_unverified"
	}
	result.Passed = result.Completed && result.Issue == ""
	return result
}

func probeCloudInventoryPreflight(ctx context.Context, selected preflightProfile, c cloudPreflightCase, transport http.RoundTripper,
	budget *preflightRequestBudget, result *cloudPreflightResult,
) string {
	if c.RedfishChassis != nil && !selected.redfish.InventoryChassisHealth {
		return "redfish_chassis_inventory_disabled"
	}
	if c.RedfishTemperature != nil && !selected.redfish.InventoryChassisTemperature {
		return "redfish_temperature_inventory_disabled"
	}
	if c.RedfishMemory != nil && !selected.redfish.InventoryMemory {
		return "redfish_memory_inventory_disabled"
	}
	if c.RedfishProcessors != nil && !selected.redfish.InventoryProcessors {
		return "redfish_processor_inventory_disabled"
	}
	if c.RedfishStorage != nil && !selected.redfish.InventoryStorage {
		return "redfish_storage_inventory_disabled"
	}
	if c.RedfishNetwork != nil && !selected.redfish.InventoryNetwork {
		return "redfish_network_inventory_disabled"
	}
	if c.RedfishFirmware != nil && !selected.redfish.InventoryFirmware {
		return "redfish_firmware_inventory_disabled"
	}
	selected.redfish.InventoryProcessors = c.RedfishProcessors != nil
	client, closeClient, err := selected.connect(ctx, c, transport, budget)
	var issue string
	if err != nil {
		issue = preflightIssue(err)
	} else if client.Identity() != c.ExpectedIdentity {
		issue = string(provider.Unauthorized)
	} else {
		scope := provider.Scope{Provider: c.Provider, RemoteIdentity: c.ExpectedIdentity, Region: c.Region, Kind: c.Kind}
		issue = scanCloudPreflight(ctx, client, scope, c, result)
	}
	if closeClient != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		err := closeClient(cleanup)
		cancel()
		if err != nil && issue == "" {
			issue = "session_cleanup_failed"
		}
	}
	return issue
}

func scanCloudPreflight(ctx context.Context, source provider.Discovery, scope provider.Scope,
	entry cloudPreflightCase, result *cloudPreflightResult,
) string {
	objects := make(map[[sha256.Size]byte]struct{})
	cursors := make(map[[sha256.Size]byte]struct{})
	var chassis, temperature redfishChassisPreflightResult
	memory := newRedfishMemoryPreflightCollector(entry.RedfishMemory)
	processors := newRedfishProcessorPreflightCollector(entry.RedfishProcessors)
	storage := newRedfishStoragePreflightCollector(entry.RedfishStorage)
	network := newRedfishNetworkPreflightCollector(entry.RedfishNetwork)
	firmware := newRedfishFirmwarePreflightCollector(entry.RedfishFirmware)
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
			key := sha256.Sum256([]byte(item.ID))
			if entry.hasRedfishHardwareProbes() {
				if _, duplicate := objects[key]; duplicate {
					return string(provider.InvalidResponse)
				}
			}
			if entry.RedfishChassis != nil {
				chassis.observe(entry.RedfishChassis, item)
			}
			if entry.RedfishTemperature != nil {
				temperature.observeTemperature(entry.RedfishTemperature, item)
			}
			memory.observe(item)
			processors.observe(item)
			storage.observe(item)
			network.observe(item)
			firmware.observe(item)
			objects[key] = struct{}{}
		}
		result.Objects = len(objects)
		if result.Objects > maxPreflightObjects {
			return "object_limit_exceeded"
		}
		if page.Next == "" {
			result.Completed = true
			if entry.RedfishChassis != nil {
				result.RedfishChassis = &chassis
			}
			if entry.RedfishTemperature != nil {
				result.RedfishTemperature = &temperature
			}
			result.RedfishMemory = memory.completed()
			result.RedfishProcessors = processors.completed()
			result.RedfishStorage = storage.completed()
			result.RedfishNetwork = network.completed()
			result.RedfishFirmware = firmware.completed()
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
