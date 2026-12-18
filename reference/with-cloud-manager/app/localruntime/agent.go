package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
)

type agent struct {
	projectScope string
	journalScope string
	journal      *operationJournal
	config       collectorConfig
	id           string
	target       *url.URL
	transport    http.RoundTripper
}

func runAgent(ctx context.Context, args []string, target *url.URL, output io.Writer, transport http.RoundTripper) (retErr error) {
	cfg, err := readCollectorConfig(args[4])
	if err != nil {
		return err
	}
	projectScope := strings.Join(args[1:3], "\x00")
	agent := agent{projectScope: projectScope, config: cfg, id: args[3], target: target.JoinPath(args[3]), transport: transport,
		journalScope: projectScope + "\x00" + args[3]}
	if args[0] == "collect" {
		return agent.runOnce(ctx, output)
	}
	if cfg.managedOperations() {
		journal, err := openOperationJournal(cfg.OperationJournal)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, journal.root.Close()) }()
		agent.journal = journal
		if len(cfg.KiriProfiles) > 0 {
			lock, err := lockKiriJournal(cfg.OperationJournal)
			if err != nil {
				return err
			}
			defer lock.Close()
			if err := cfg.recoverKiri(ctx); err != nil {
				return err
			}
		}
	}
	feeds, err := agent.podFeeds()
	if err != nil {
		return err
	}
	return agent.watch(ctx, output, feeds)
}

func (a agent) watch(ctx context.Context, output io.Writer, feeds []*podFeed) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var group sync.WaitGroup
	var outputLock sync.Mutex
	monitor := func(label string, interval time.Duration, critical bool, work func(context.Context) error) {
		group.Go(func() {
			err := watchLocalWork(ctx, work, interval, func() error {
				outputLock.Lock()
				defer outputLock.Unlock()
				_, err := fmt.Fprintln(output, label)
				return err
			})
			if critical {
				cancel(err)
			} else if ctx.Err() == nil {
				outputLock.Lock()
				_, writeErr := fmt.Fprintln(output, label)
				outputLock.Unlock()
				if writeErr != nil {
					cancel(writeErr)
				}
			}
		})
	}
	monitor("local runtime observation did not complete", 20*time.Second, true, func(ctx context.Context) error {
		return a.runOnce(ctx, io.Discard)
	})
	if a.journal != nil {
		reportFailure := func(id, kind, phase string) error {
			outputLock.Lock()
			defer outputLock.Unlock()
			_, err := fmt.Fprintf(output, "Site operation %s (%s) reported an error at %s\n", id, kind, phase)
			return err
		}
		for range max(1, a.config.OperationWorkers) {
			monitor("local runtime operation did not complete", 20*time.Second, true, func(ctx context.Context) error {
				return a.runOperationQueue(ctx, reportFailure)
			})
		}
	}
	if a.journal != nil && len(a.config.GatewayReleaseProfiles) > 0 {
		monitor("gateway release preflight reported an error", 3*time.Second, false, a.pollGatewayReleasePreflights)
	}
	if a.journal != nil && len(a.config.NativeLNMPReleases) > 0 {
		monitor("native LNMP preflight reported an error", 3*time.Second, false, a.pollNativeLNMPPreflight)
	}
	if a.journal != nil && len(a.config.ComposeCatalog) > 0 {
		monitor("Compose site preflight reported an error", 3*time.Second, false, a.pollComposeCatalog)
	}
	if a.journal != nil && a.config.FirewallConsole {
		monitor("firewall preflight reported an error", 3*time.Second, false, a.pollFirewallPreflights)
	}
	if a.journal != nil && a.config.ProjectReleaseConsole {
		monitor("project release preflight reported an error", 3*time.Second, false, a.pollProjectReleasePreflights)
	}
	if len(a.config.PostgresInventorySources) != 0 {
		monitor("PostgreSQL catalog read reported an error", 2*time.Second, false, func(ctx context.Context) error {
			return a.pollDatabaseCatalog(ctx, postgresCatalogSegment)
		})
	}
	if len(a.config.MySQLInventorySources) != 0 {
		monitor("MySQL catalog read reported an error", 2*time.Second, false, func(ctx context.Context) error {
			return a.pollDatabaseCatalog(ctx, mysqlCatalogSegment)
		})
	}
	if a.config.ProjectLogJournalctl != "" {
		monitor("native project diagnostics reported an error", 3*time.Second, false, a.pollProjectLogs)
	}
	if len(a.config.NativeLNMPReclaimRepositories) > 0 {
		var after string
		monitor("native LNMP reclamation observation reported an error", 20*time.Second, false, func(ctx context.Context) error {
			return a.pollNativeLNMPReclaims(ctx, &after)
		})
	}
	if a.journal != nil && len(a.config.NativeLNMPProvisions) > 0 {
		monitor("native LNMP provision preflight reported an error", 3*time.Second, false, a.pollNativeLNMPProvisionPreflights)
	}
	if a.journal != nil && len(a.config.NativeLNMPDatabases) > 0 {
		monitor("native LNMP database preflight reported an error", 3*time.Second, false, a.pollNativeLNMPDatabasePreflights)
	}
	if a.journal != nil && a.config.NativeLNMPPackageProfile != "" {
		monitor("native LNMP package preflight reported an error", 3*time.Second, false, a.pollNativeLNMPPackagePreflights)
	}
	if a.journal != nil && len(a.config.ProjectRuntimes) > 0 {
		monitor("project runtime preflight reported an error", 3*time.Second, false, a.pollProjectRuntimePreflights)
	}
	if a.journal != nil && len(a.config.ContainerLifecycles) > 0 {
		var cache containerLimitCache
		if a.config.ContainerLifecycleConsole {
			monitor("Podman limit observation failed", 20*time.Second, false, func(ctx context.Context) error { return cache.collect(ctx, a.config) })
		}
		monitor("container lifecycle preflight reported an error", 3*time.Second, false, func(ctx context.Context) error { return a.pollContainerLifecyclePreflights(ctx, &cache) })
	}
	if a.journal != nil && len(a.config.CertificateBindings) > 0 {
		monitor("site certificate preflight reported an error", 3*time.Second, false, a.pollCertificatePreflight)
	}
	if a.journal != nil && len(a.config.CertificateSelfSigned) > 0 {
		monitor("site self-signed certificate preflight reported an error", 3*time.Second, false, a.pollCertificateSelfSignedPreflight)
	}
	if a.journal != nil && len(a.config.CertificateAutomation) > 0 {
		monitor("site ACME preflight reported an error", 3*time.Second, false, a.pollCertificateACMEPreflight)
		for _, path := range a.config.CertificateAutomation {
			monitor("site ACME ingress renewal reported an error", 10*time.Second, false,
				func(ctx context.Context) error { return reconcileSiteACMEIngress(ctx, path) })
		}
	}
	if a.journal != nil && len(a.config.GatewayProfiles) > 0 {
		monitor("site retirement preflight reported an error", 3*time.Second, false, a.pollRetirementPreflight)
	}
	if a.journal != nil && len(a.config.PVCRecoveries) > 0 {
		monitor("PVC file recovery preflight reported an error", 3*time.Second, false, a.pollPVCRecoveryPreflight)
	}
	if a.journal != nil && len(a.config.ClickHouseRestores)+len(a.config.KeeperApprovals) > 0 {
		monitor("ClickHouse recovery preflight reported an error", 3*time.Second, false, a.pollClickHousePreflight)
	}
	if a.journal != nil && len(a.config.CacheAOFRestores) > 0 {
		monitor("cache AOF recovery preflight reported an error", 3*time.Second, false, a.pollCacheAOFPreflight)
	}
	if a.journal != nil && len(a.config.SiteRecoveryDrills) > 0 {
		monitor("joint site recovery preflight reported an error", 3*time.Second, false, a.pollSiteRecoveryPreflight)
	}
	if a.journal != nil && len(a.config.PostgresPITR)+len(a.config.MySQLPITR) > 0 {
		monitor("database point-in-time recovery preflight reported an error", 3*time.Second, false, a.pollPITRPreflight)
	}
	if len(a.config.PodmanResources) > 0 {
		monitor("Podman resource preflight reported an error", 3*time.Second, false, a.pollPodmanPreflight)
	}
	if len(a.config.DockerResources) > 0 {
		monitor("Docker resource preflight reported an error", 3*time.Second, false, a.pollDockerResourcePreflight)
	}
	if len(a.config.Workspaces) > 0 {
		monitor("file workspace observation did not complete", 2*time.Second, false, a.pollWorkspaceRead)
	}
	for _, source := range a.config.WebsiteCertificates {
		monitor("website certificate observation reported a failure", time.Minute, false,
			func(ctx context.Context) error { return a.publishWebsiteCertificates(ctx, source) })
	}
	for _, source := range a.config.WebsiteTraffic {
		feed := websiteTrafficFeed{source: source}
		monitor("website access statistics could not be collected", 2*time.Second, false,
			func(ctx context.Context) error { return a.publishWebsiteTraffic(ctx, &feed) })
	}
	for _, source := range a.config.IntegritySources {
		monitor("site integrity result could not be published", time.Minute, false,
			func(ctx context.Context) error { return a.publishSiteIntegrity(ctx, source) })
	}
	if len(a.config.MalwareSources) > 0 {
		monitor("site malware scan or publication did not complete", 5*time.Minute, false, a.publishSiteMalwareScans)
	}
	for _, profile := range a.config.FirewallScans {
		monitor("site firewall observation could not be collected", 20*time.Second, false,
			func(ctx context.Context) error { return a.publishFirewallScan(ctx, profile) })
	}
	for _, feed := range feeds {
		monitor("pod monitoring observation did not complete", 3*time.Second, false, func(ctx context.Context) error { return a.pollPods(ctx, feed) })
		if feed.collectMetrics {
			monitor("pod usage observation did not complete", 30*time.Second, false, func(ctx context.Context) error { return a.pollPodUsage(ctx, feed) })
		}
		if feed.collectEvents {
			monitor("pod event observation did not complete", 45*time.Second, false, func(ctx context.Context) error { return a.pollPodEvents(ctx, feed) })
		}
		if feed.collectLogs {
			monitor("pod log request did not complete", 4*time.Second, false, func(ctx context.Context) error { return a.pollPodLogs(ctx, feed) })
		}

	}
	for _, source := range a.config.monitoredDockerSources() {
		feed := &dockerMonitorFeed{source: source}
		monitor("container observation or usage sampling failed", 20*time.Second, false,
			func(ctx context.Context) error { return a.pollDockerMonitor(ctx, feed) })
		if source.MonitorLogs {
			monitor("container log request did not complete", 4*time.Second, false,
				func(ctx context.Context) error { return a.pollDockerLogs(ctx, source) })
		}
	}
	for _, source := range a.config.ContainerdSources {
		feed := &containerdMonitorFeed{source: source}
		monitor("containerd monitoring observation did not complete", 20*time.Second, false,
			func(ctx context.Context) error { return a.pollContainerdMonitor(ctx, feed) })
		if source.MonitorLogs {
			monitor("containerd diagnostic log request did not complete", 4*time.Second, false,
				func(ctx context.Context) error { return a.pollContainerLogs(ctx, source.Name, source.diagnosticLines) })
		}
	}
	group.Wait()
	return context.Cause(ctx)
}

func watchLocalWork(ctx context.Context, run func(context.Context) error, interval time.Duration, notify func() error) error {
	for ctx.Err() == nil {
		err := run(ctx)
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			var status *projecthttp.StatusError
			if errors.As(err, &status) && (status.Status == http.StatusForbidden || status.Status == http.StatusNotFound) {
				return err
			}
			if err := notify(); err != nil {
				return err
			}
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	return ctx.Err()
}

func (a agent) token() (string, error) {
	data, err := privateFile(a.config.TokenFile, 4096)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

func (a agent) runOnce(ctx context.Context, output io.Writer) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	plan := projecthttp.Request{Target: a.target.JoinPath("observation"), Method: http.MethodGet, Status: http.StatusOK}
	var response bytes.Buffer
	if err := projecthttp.Run(ctx, plan, token, nil, &response, a.transport); err != nil {
		return err
	}
	var binding Connector
	if json.Unmarshal(response.Bytes(), &binding) != nil || binding.ID != a.id ||
		binding.Sequence < 0 || binding.Sequence == math.MaxInt64 {
		return errObservation
	}
	if binding.Status == "revoked" {
		return &projecthttp.StatusError{Status: http.StatusForbidden}
	}

	sampleBudget := 12 * time.Second
	if a.config.expandedSampleBudget() {
		sampleBudget = 25 * time.Second
	}
	sampling, cancel := context.WithTimeout(ctx, sampleBudget)
	items, sampleErr := collectRuntime(sampling, a.config)
	cancel()
	report := Report{Sequence: binding.Sequence + 1}
	if items != nil {
		report.Resources = &items
	}
	body, err := json.Marshal(report)
	if err != nil {
		return err
	}
	plan = projecthttp.Request{Target: a.target.JoinPath("observation"), Method: http.MethodPut, Status: http.StatusOK, Body: body}
	err = projecthttp.Run(ctx, plan, token, nil, output, a.transport)
	return errors.Join(err, sampleErr)
}

func collectRuntime(ctx context.Context, config collectorConfig) ([]Resource, error) {
	items := []Resource{}
	for _, backend := range []struct {
		config *vmSource
		kind   string
	}{{config.Colima, "colima-profile"}, {config.Lima, "lima-vm"}} {
		if backend.config == nil {
			continue
		}
		observed, err := collectVMs(ctx, *backend.config, backend.kind)
		if err != nil {
			return nil, err
		}
		items = append(items, observed...)
	}
	if config.Docker != nil {
		observed, err := collectDocker(ctx, *config.Docker)
		if err != nil {
			return nil, err
		}
		items = append(items, observed...)
	}
	for _, source := range config.PodmanCompose {
		observed, err := collectPodmanCompose(ctx, source)
		if err != nil {
			return nil, err
		}
		items = append(items, observed...)
	}
	binds := make(map[string][]RegistryConsumer, len(config.RegistryProfiles))
	items, err := config.collectEngineInventory(ctx, items, binds)
	if err != nil {
		return nil, err
	}
	registries, registryErr := config.collectRegistryProfiles(ctx, binds)
	if ctx.Err() != nil {
		return nil, errors.Join(ctx.Err(), registryErr)
	}
	items = append(items, registries...)
	var serviceErr error
	if config.LinuxHost != nil {
		item, err := readLinuxHost(ctx, *config.LinuxHost)
		if err != nil {
			return nil, err
		}
		if config.ServiceConsole {
			item.Host.ServiceControls, serviceErr = collectHostServiceControls(ctx, config.ServiceProfiles, item.ID)
		}
		items = append(items, item)
	}
	clusters, err := config.kiriClusters(ctx)
	if err != nil {
		return nil, err
	}
	items = append(items, clusters...)
	for _, path := range config.KubernetesProfiles {
		source, err := loadKubernetesSource(path)
		if err != nil {
			return nil, err
		}
		observed, err := collectKubernetes(ctx, source)
		if err != nil {
			return nil, err
		}
		items = append(items, observed...)
	}
	projectPaths, err := config.projectReleasePaths()
	if err != nil {
		return nil, err
	}
	projects, err := collectNativeProjects(ctx, projectPaths, config.ProjectLogJournalctl != "")
	if err != nil {
		return nil, err
	}
	items = append(items, projects...)
	protection, protectionErr := collectProtectionStatuses(config.ProtectionStatuses, time.Now())
	items = append(items, protection...)
	archives, archiveErr := collectMySQLArchiveHealth(config.MySQLArchiveSources, time.Now())
	items = append(items, archives...)
	mysql, mysqlErr := collectMySQLInventory(ctx, config.MySQLInventorySources)
	items = append(items, mysql...)
	wal, walErr := collectPostgresWALHealth(ctx, config.PostgresWALSources)
	items = append(items, wal...)
	postgres, postgresErr := collectPostgresInventory(ctx, config.PostgresInventorySources)
	items = append(items, postgres...)
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	if !(Report{Sequence: 1, Resources: &items}).valid() {
		return nil, errObservation
	}
	return items, errors.Join(registryErr, serviceErr, protectionErr, archiveErr, walErr, postgresErr, mysqlErr)
}
