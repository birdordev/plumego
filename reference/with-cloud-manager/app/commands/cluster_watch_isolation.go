package commands

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const maxWatchIsolationManifest = 2 << 20

type watchIsolationSite struct {
	Region     string `json:"region"`
	Cluster    string `json:"cluster"`
	ScheduleID string `json:"schedule_id"`
}

type watchIsolationCoordinates struct {
	Tenant                      string             `json:"tenant"`
	Project                     string             `json:"project"`
	Account                     string             `json:"account"`
	HealthyAccount              string             `json:"healthy_account,omitempty"`
	Provider                    string             `json:"provider"`
	APIRevision                 string             `json:"api_revision"`
	ControllerRevision          string             `json:"controller_revision,omitempty"`
	KubernetesVersion           string             `json:"kubernetes_version,omitempty"`
	HealthyKubernetesVersion    string             `json:"healthy_kubernetes_version,omitempty"`
	ClusterVersionObservedSince *time.Time         `json:"cluster_version_observed_since,omitempty"`
	FaultStartedAt              time.Time          `json:"fault_started_at"`
	FaultEndedAt                time.Time          `json:"fault_ended_at"`
	RecoveryDeadline            time.Time          `json:"recovery_deadline"`
	Healthy                     watchIsolationSite `json:"healthy"`
	Affected                    watchIsolationSite `json:"affected"`
}

type watchIsolationPolicy struct {
	watchIsolationCoordinates
	Version          int                `json:"version"`
	HealthyMinRounds int                `json:"healthy_min_successful_rounds"`
	HealthyMaxWait   *int64             `json:"healthy_max_p95_ms"`
	ObservedSince    time.Time          `json:"observed_since"`
	Expected         []workloadIdentity `json:"expected_affected_workloads"`
}

type watchIsolationReport struct {
	watchIsolationCoordinates
	Version                 int                                  `json:"version"`
	APIBase                 string                               `json:"api_base"`
	ManifestSHA256          string                               `json:"manifest_sha256"`
	DispatchLogSHA256       string                               `json:"dispatch_log_sha256"`
	HealthyMinRounds        int                                  `json:"healthy_min_successful_rounds"`
	HealthyMaxWait          int64                                `json:"healthy_max_p95_ms"`
	HealthyWait             DispatchWaitStats                    `json:"healthy_wait"`
	HealthySuccessfulRounds int                                  `json:"healthy_successful_rounds"`
	AffectedClaims          int                                  `json:"affected_fault_window_claims"`
	AffectedFailedRounds    int                                  `json:"affected_fault_window_failed_rounds"`
	RecoveryRounds          int                                  `json:"affected_recovery_successful_rounds"`
	RecoveredSnapshot       *watchRecoverySnapshot               `json:"recovered_snapshot,omitempty"`
	AffectedSnapshot        string                               `json:"affected_snapshot"`
	HealthyClusterVersion   *inventory.ClusterVersionObservation `json:"healthy_cluster_version,omitempty"`
	AffectedClusterVersion  *inventory.ClusterVersionObservation `json:"affected_cluster_version,omitempty"`
	ObservedSince           time.Time                            `json:"observed_since"`
	AffectedObservedAt      time.Time                            `json:"affected_observed_at"`
	RecoveryWatchStartedAt  *time.Time                           `json:"recovery_watch_started_at,omitempty"`
	Issues                  []string                             `json:"issues"`
	ThresholdMet            bool                                 `json:"threshold_met"`
}

type watchRecoverySnapshot struct {
	ID             string                               `json:"id"`
	Fence          int64                                `json:"fence"`
	ObservedAt     time.Time                            `json:"observed_at"`
	CommittedBy    time.Time                            `json:"committed_by"`
	ClusterVersion *inventory.ClusterVersionObservation `json:"cluster_version,omitempty"`
}

func (p watchIsolationCoordinates) scope(site watchIsolationSite) clusterVerificationScope {
	account := p.Account
	if site == p.Healthy && p.HealthyAccount != "" {
		account = p.HealthyAccount
	}
	return clusterVerificationScope{Tenant: p.Tenant, Project: p.Project, Account: account, Region: site.Region, Cluster: site.Cluster}
}

func (p watchIsolationCoordinates) clusterVersion(site watchIsolationSite) string {
	if site == p.Healthy && p.HealthyKubernetesVersion != "" {
		return p.HealthyKubernetesVersion
	}
	return p.KubernetesVersion
}

func (p watchIsolationCoordinates) validProviderScope() bool {
	switch p.Provider {
	case provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS:
		return p.HealthyAccount == "" && p.HealthyKubernetesVersion == ""
	case provider.KubernetesSite:
		_, healthyOK := provider.KubernetesSiteIdentity(p.Healthy.Region, p.Healthy.Cluster)
		_, affectedOK := provider.KubernetesSiteIdentity(p.Affected.Region, p.Affected.Cluster)
		return healthyOK && affectedOK && p.Healthy.Cluster != p.Affected.Cluster &&
			p.HealthyAccount != "" && p.HealthyAccount != p.Account &&
			provider.ValidKubernetesGitVersion(p.HealthyKubernetesVersion) && provider.ValidKubernetesGitVersion(p.KubernetesVersion) &&
			p.ClusterVersionObservedSince != nil && models.ValidBuildRevision(p.ControllerRevision)
	default:
		return false
	}
}

func (p watchIsolationPolicy) valid(tenant, project string) bool {
	_, healthyErr := controller.ParseScheduleID(p.Healthy.ScheduleID)
	_, affectedErr := controller.ParseScheduleID(p.Affected.ScheduleID)
	return p.Version == 1 && p.validProviderScope() && models.ValidBuildRevision(p.APIRevision) && p.scope(p.Healthy).valid(tenant, project) &&
		(p.ControllerRevision == "" || models.ValidBuildRevision(p.ControllerRevision)) &&
		p.scope(p.Affected).valid(tenant, project) && healthyErr == nil && affectedErr == nil &&
		(p.KubernetesVersion == "" || releaseIdentifier(p.KubernetesVersion)) &&
		(p.ClusterVersionObservedSince == nil || (p.KubernetesVersion != "" && !p.ClusterVersionObservedSince.IsZero() &&
			!p.ClusterVersionObservedSince.After(p.FaultStartedAt))) &&
		p.Healthy.ScheduleID != p.Affected.ScheduleID && (p.Healthy.Region != p.Affected.Region || p.Healthy.Cluster != p.Affected.Cluster) &&
		!p.FaultStartedAt.IsZero() && p.FaultStartedAt.Before(p.FaultEndedAt) && p.FaultEndedAt.Before(p.RecoveryDeadline) &&
		!p.ObservedSince.IsZero() && p.HealthyMinRounds > 0 && p.HealthyMinRounds <= maxDispatchStatsClaims &&
		p.HealthyMaxWait != nil && *p.HealthyMaxWait >= 0
}

func readWatchIsolationPolicy(raw []byte, tenant, project string) (watchIsolationPolicy, []provider.ClusterWorkload, error) {
	var policy watchIsolationPolicy
	if len(raw) > maxWatchIsolationManifest || !models.DecodeUniqueJSONObject(raw, &policy, true) || !policy.valid(tenant, project) {
		return policy, nil, errors.New("invalid Kubernetes watch isolation manifest")
	}
	expected, err := normalizeExpectedWorkloadIdentities(policy.Expected)
	return policy, expected, err
}

func newWatchIsolationReport(base *url.URL, raw []byte, policy watchIsolationPolicy) watchIsolationReport {
	return watchIsolationReport{
		watchIsolationCoordinates: policy.watchIsolationCoordinates, Version: 1, APIBase: base.String(),
		ManifestSHA256: releaseSHA256(raw), HealthyMinRounds: policy.HealthyMinRounds,
		HealthyMaxWait: *policy.HealthyMaxWait, ObservedSince: policy.ObservedSince.UTC(), Issues: []string{},
	}
}

func runClusterWatchIsolation(ctx context.Context, base, project *url.URL, tenant, projectID, token string,
	args []string, input io.Reader, output io.Writer, transport http.RoundTripper,
) (retErr error) {
	flags := flag.NewFlagSet("verify-cluster-watch-isolation", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	logPath := flags.String("dispatch-log", "", "")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *logPath == "" {
		return errors.New(governanceUsage)
	}
	if input == nil {
		return errors.New("a Kubernetes watch isolation manifest on standard input is required")
	}
	raw, err := io.ReadAll(io.LimitReader(input, maxWatchIsolationManifest+1))
	if err != nil {
		return err
	}
	policy, expected, err := readWatchIsolationPolicy(raw, tenant, projectID)
	if err != nil {
		return err
	}

	capture, err := os.Open(*logPath)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, capture.Close()) }()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	report := newWatchIsolationReport(base, raw, policy)
	if err := report.readDispatch(ctx, capture, inventory.WorkloadIdentitiesDigest(expected)); err != nil {
		return err
	}

	if transport == nil {
		transport = http.DefaultTransport
	}
	checked := &releaseRevisionTransport{next: transport, expected: policy.APIRevision}
	if err := report.readLive(ctx, project, token, checked, expected); err != nil {
		return workloadVerificationReadError(err, checked)
	}
	report.ThresholdMet = len(report.Issues) == 0
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return err
	}
	if !report.ThresholdMet {
		return errors.New("watch isolation evidence did not meet the approved thresholds")
	}
	return nil
}

func (r *watchIsolationReport) readLive(ctx context.Context, project *url.URL, token string, transport http.RoundTripper,
	expected []provider.ClusterWorkload,
) error {
	healthy, err := readVerificationWatchStatus(ctx, r.scope(r.Healthy).target(project, "workloads/status"), token, transport)
	if err != nil {
		return err
	}
	if !r.matchesPlan(healthy, r.Healthy) {
		return errors.New("healthy watch plan does not match the approved cluster scope")
	}
	scope := r.scope(r.Affected)
	snapshot, observed, err := readWorkloadVerificationSnapshot(ctx, scope.target(project, "workloads"), token, transport)
	if err != nil {
		return err
	}
	status, err := readVerificationWatchStatus(ctx, scope.target(project, "workloads/status"), token, transport)
	if err != nil {
		return err
	}
	if !r.matchesPlan(status, r.Affected) {
		return errors.New("affected watch plan does not match the approved cluster scope")
	}
	r.HealthyClusterVersion, r.AffectedClusterVersion = healthy.ClusterVersion, status.ClusterVersion
	if !r.approvedClusterVersion(r.Healthy, healthy.ClusterVersion, healthy.AsOf) {
		r.Issues = append(r.Issues, "healthy_cluster_version_unverified")
	}
	if !r.approvedClusterVersion(r.Affected, status.ClusterVersion, status.AsOf) {
		r.Issues = append(r.Issues, "affected_cluster_version_unverified")
	}
	started, issue, err := verifyClusterWorkloadWatch(status, snapshot, r.FaultEndedAt)
	if err != nil {
		return err
	}
	r.AffectedSnapshot, r.AffectedObservedAt, r.RecoveryWatchStartedAt = snapshot.Snapshot, snapshot.ObservedAt.UTC(), started
	if snapshot.ObservedAt.Before(r.ObservedSince) {
		r.Issues = append(r.Issues, "snapshot_before_minimum")
	}
	if !sameWorkloadIdentities(expected, observed) {
		r.Issues = append(r.Issues, "workload_set_mismatch")
	}
	if issue != "" {
		r.Issues = append(r.Issues, issue)
	}
	return nil
}

func (r watchIsolationReport) matchesPlan(status inventory.ClusterWorkloadStatus, site watchIsolationSite) bool {
	return status.Watch != nil && status.Watch.ScheduleID == site.ScheduleID && status.Watch.Provider == r.Provider
}

func (r watchIsolationReport) approvedClusterVersion(site watchIsolationSite, version *inventory.ClusterVersionObservation, at time.Time) bool {
	return r.ClusterVersionObservedSince == nil || (version != nil && version.Version == r.clusterVersion(site) &&
		!version.ObservedAt.Before(*r.ClusterVersionObservedSince) && !version.ObservedAt.After(at))
}
