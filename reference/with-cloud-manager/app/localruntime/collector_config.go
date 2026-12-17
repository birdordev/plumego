package localruntime

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"with-cloud-manager/app/delivery"
)

var errConfig = errors.New("invalid private local inventory configuration")

type collectorConfig struct {
	KiriProfiles              []string                   `json:"kiri_profiles,omitempty"`
	MySQLInventorySources     []mysqlInventorySource     `json:"mysql_instances,omitempty"`
	PostgresInventorySources  []postgresInventorySource  `json:"postgres_instances,omitempty"`
	PostgresWALSources        []postgresWALSource        `json:"postgres_wal_archives,omitempty"`
	ProtectionStatuses        []protectionStatusSource   `json:"protection_statuses,omitempty"`
	MySQLArchiveSources       []mysqlArchiveSource       `json:"mysql_binlog_archives,omitempty"`
	RegistryProfiles          registryProfiles           `json:"registry_profiles,omitempty"`
	PodmanResources           []string                   `json:"podman_resource_profiles,omitempty"`
	DockerResources           []string                   `json:"docker_resource_profiles,omitempty"`
	WorkspaceGroups           map[string][]string        `json:"workspace_groups,omitempty"`
	Workspaces                []workspaceMount           `json:"workspaces,omitempty"`
	WebsiteCertificates       []websiteCertificateSource `json:"website_certificates,omitempty"`
	WebsiteTraffic            []websiteTrafficSource     `json:"website_traffic,omitempty"`
	MalwareSources            []siteScanSource           `json:"site_malware_sources,omitempty"`
	IntegritySources          []siteScanSource           `json:"site_integrity_sources,omitempty"`
	FirewallScanKeyFile       string                     `json:"firewall_scan_key_file,omitempty"`
	FirewallScans             []string                   `json:"firewall_scan_profiles,omitempty"`
	QuarantineApprovals       []string                   `json:"site_quarantine_profiles,omitempty"`
	FirewallChanges           []string                   `json:"firewall_change_profiles,omitempty"`
	FirewallConsole           bool                       `json:"firewall_console,omitempty"`
	OperationWorkers          int                        `json:"operation_workers,omitempty"`
	LinuxHost                 *linuxHostSource           `json:"linux_host,omitempty"`
	OperationJournal          string                     `json:"operation_journal,omitempty"`
	KubernetesInstalls        []string                   `json:"kubernetes_installs,omitempty"`
	KubernetesReleases        []string                   `json:"kubernetes_releases,omitempty"`
	KubernetesProfiles        []string                   `json:"kubernetes_profiles,omitempty"`
	ManagedContainers         []string                   `json:"managed_containers,omitempty"`
	ContainerLifecycles       []string                   `json:"container_lifecycle_profiles,omitempty"`
	FileProfiles              []string                   `json:"file_profiles,omitempty"`
	ServiceProfiles           []string                   `json:"service_profiles,omitempty"`
	ServiceConsole            bool                       `json:"service_console,omitempty"`
	ProjectReleases           []string                   `json:"project_release_profiles,omitempty"`
	ProjectRegistry           string                     `json:"project_registry,omitempty"`
	ProjectRetentionSeconds   int                        `json:"project_retention_seconds,omitempty"`
	ProjectDataBackups        []projectDataBackupProfile `json:"project_data_backups,omitempty"`
	ProjectRegistrations      []string                   `json:"project_registration_templates,omitempty"`
	ProjectRuntimeConsole     bool                       `json:"project_runtime_console,omitempty"`
	ContainerLifecycleConsole bool                       `json:"container_lifecycle_console,omitempty"`
	ProjectReleaseConsole     bool                       `json:"project_release_console,omitempty"`
	ProjectLogJournalctl      string                     `json:"project_log_journalctl,omitempty"`
	NativeLNMPProvisions      []string                   `json:"native_lnmp_provision_profiles,omitempty"`
	NativeLNMPDatabases       []string                   `json:"native_lnmp_database_profiles,omitempty"`
	NativeLNMPPackageProfile  string                     `json:"native_lnmp_package_profile,omitempty"`
	ProjectRuntimes           []string                   `json:"project_runtime_profiles,omitempty"`
	SiteRecoveryDrills        []string                   `json:"site_recovery_drills,omitempty"`
	PVCRecoveries             []string                   `json:"pvc_recovery_profiles,omitempty"`
	PostgresPITR              []string                   `json:"postgres_pitr_profiles,omitempty"`
	MySQLPITR                 []string                   `json:"mysql_pitr_profiles,omitempty"`
	KeeperApprovals           []string                   `json:"clickhouse_keeper_approvals,omitempty"`
	CacheAOFRestores          []string                   `json:"cache_aof_restore_profiles,omitempty"`
	ClickHouseRestores        []string                   `json:"clickhouse_restore_profiles,omitempty"`
	DatabaseProfiles          []string                   `json:"database_profiles,omitempty"`
	NativeLNMPReleases        []string                   `json:"native_lnmp_releases,omitempty"`
	CertificateSelfSigned     []string                   `json:"certificate_self_signed_profiles,omitempty"`
	CertificateAutomation     []string                   `json:"certificate_automation_profiles,omitempty"`
	CertificateBindings       []string                   `json:"certificate_binding_profiles,omitempty"`
	GatewayReleaseProfiles    []string                   `json:"gateway_release_profiles,omitempty"`
	GatewayProfiles           []string                   `json:"gateway_profiles,omitempty"`
	ComposeProfiles           []string                   `json:"compose_profiles,omitempty"`
	ComposeCatalog            []composeCatalogEntry      `json:"compose_catalog,omitempty"`
	PodmanCompose             []podmanComposeSource      `json:"podman_compose,omitempty"`
	ContainerSources          []dockerSource             `json:"container_sources,omitempty"`
	ContainerdSources         []containerdSource         `json:"containerd_sources,omitempty"`
	TokenFile                 string                     `json:"token_file"`
	Docker                    *dockerSource              `json:"docker,omitempty"`
	Colima                    *vmSource                  `json:"colima,omitempty"`
	Lima                      *vmSource                  `json:"lima,omitempty"`

	NativeLNMPReclaimRepositories []string `json:"native_lnmp_reclaim_repositories,omitempty"`
}

type vmSource struct {
	CollectGuestStats bool     `json:"collect_guest_stats,omitempty"`
	Binary            string   `json:"binary"`
	Names             []string `json:"names"`
	ManagedHome       string   `json:"managed_home,omitempty"`
}

type dockerSource struct {
	Runtime       string   `json:"runtime,omitempty"`
	CollectStats  bool     `json:"collect_stats,omitempty"`
	Socket        string   `json:"socket"`
	EngineID      string   `json:"engine_id"`
	Name          string   `json:"name"`
	Projects      []string `json:"projects"`
	ColimaProfile string   `json:"colima_profile,omitempty"`
	Monitor       bool     `json:"monitor_containers,omitempty"`
	MonitorLogs   bool     `json:"monitor_logs,omitempty"`
	Containers    []string `json:"containers,omitempty"`
}

func readCollectorConfig(path string) (collectorConfig, error) {
	var cfg collectorConfig
	data, err := privateFile(path, 16<<10)
	if err != nil {
		return cfg, err
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	var extra json.RawMessage
	if decoder.Decode(&cfg) != nil || decoder.Decode(&extra) != io.EOF || !cleanAbsolute(cfg.TokenFile) ||
		(cfg.Docker == nil && cfg.Colima == nil && cfg.Lima == nil && cfg.LinuxHost == nil && len(cfg.KubernetesProfiles) == 0 && len(cfg.RegistryProfiles) == 0 &&
			len(cfg.ContainerSources) == 0 && len(cfg.ContainerdSources) == 0 && len(cfg.WebsiteTraffic) == 0 && len(cfg.ProtectionStatuses) == 0 && len(cfg.MySQLArchiveSources) == 0 && len(cfg.PostgresWALSources) == 0 && len(cfg.PostgresInventorySources) == 0 && len(cfg.MySQLInventorySources) == 0 && len(cfg.WebsiteCertificates) == 0 && len(cfg.Workspaces) == 0 &&
			len(cfg.IntegritySources) == 0 && len(cfg.MalwareSources) == 0 && len(cfg.FirewallScans) == 0 && len(cfg.FirewallChanges) == 0 && len(cfg.GatewayReleaseProfiles) == 0 && len(cfg.QuarantineApprovals) == 0 && len(cfg.PodmanResources) == 0 && len(cfg.DockerResources) == 0 && len(cfg.SiteRecoveryDrills) == 0 && len(cfg.ProjectRuntimes) == 0 && len(cfg.ProjectReleases) == 0 && cfg.ProjectRegistry == "" &&
			len(cfg.ContainerLifecycles) == 0 && len(cfg.NativeLNMPReleases) == 0 && cfg.NativeLNMPPackageProfile == "" && len(cfg.NativeLNMPDatabases) == 0 && len(cfg.NativeLNMPProvisions) == 0 && len(cfg.NativeLNMPReclaimRepositories) == 0 && !cfg.hasCertificateOperations() && len(cfg.PVCRecoveries) == 0 && len(cfg.PostgresPITR) == 0 && len(cfg.MySQLPITR) == 0 && len(cfg.KeeperApprovals) == 0 && len(cfg.ClickHouseRestores) == 0 && len(cfg.CacheAOFRestores) == 0 && len(cfg.PodmanCompose) == 0) ||
		cfg.FirewallScanKeyFile != "" && (!cleanAbsolute(cfg.FirewallScanKeyFile) || len(cfg.FirewallScans) == 0) ||
		cfg.LinuxHost != nil && !cfg.LinuxHost.valid() || cfg.OperationWorkers < 0 || cfg.OperationWorkers > 4 ||
		cfg.FirewallConsole && (len(cfg.FirewallChanges) == 0 || !cleanAbsolute(cfg.OperationJournal)) ||
		cfg.ServiceConsole && (cfg.LinuxHost == nil || len(cfg.ServiceProfiles) == 0 || cfg.OperationWorkers == 0 || !cleanAbsolute(cfg.OperationJournal)) ||
		cfg.hasHostDeviceOperations() && (cfg.OperationWorkers == 0 || !cleanAbsolute(cfg.OperationJournal)) ||
		(len(cfg.QuarantineApprovals) != 0 || len(cfg.GatewayReleaseProfiles) != 0) && (cfg.OperationWorkers == 0 || !cleanAbsolute(cfg.OperationJournal)) ||
		len(cfg.NativeLNMPReclaimRepositories) > 8 || len(cfg.NativeLNMPProvisions) > maxNativeLNMPProvisions || len(cfg.NativeLNMPProvisions) != 0 && (cfg.OperationWorkers == 0 || !cleanAbsolute(cfg.OperationJournal)) ||
		len(cfg.NativeLNMPDatabases) > maxNativeLNMPDatabases || len(cfg.NativeLNMPDatabases) != 0 && (cfg.OperationWorkers == 0 || !cleanAbsolute(cfg.OperationJournal)) ||
		cfg.NativeLNMPPackageProfile != "" && (!cleanAbsolute(cfg.NativeLNMPPackageProfile) || cfg.OperationWorkers == 0 || !cleanAbsolute(cfg.OperationJournal)) ||
		cfg.ProjectRuntimeConsole && (len(cfg.ProjectRuntimes) == 0 || cfg.OperationWorkers == 0 || !cleanAbsolute(cfg.OperationJournal)) ||
		cfg.ContainerLifecycleConsole && (len(cfg.ContainerLifecycles) == 0 || cfg.OperationWorkers == 0 || !cleanAbsolute(cfg.OperationJournal)) ||
		cfg.ProjectReleaseConsole && (len(cfg.ProjectReleases) == 0 && cfg.ProjectRegistry == "" || cfg.OperationWorkers == 0 || !cleanAbsolute(cfg.OperationJournal)) ||
		cfg.ProjectRegistry != "" && (!cleanAbsolute(cfg.ProjectRegistry) || !cfg.ProjectReleaseConsole) ||
		!validProjectDataBackupProfiles(cfg) ||
		cfg.ProjectRetentionSeconds != 0 && (cfg.ProjectRegistry == "" || cfg.ProjectRetentionSeconds < 1 || cfg.ProjectRetentionSeconds > 365*24*60*60) ||
		len(cfg.ProjectRegistrations) != 0 && (cfg.ProjectRegistry == "" || len(cfg.ProjectRegistrations) > maxProjectRegistrations) ||
		cfg.ProjectLogJournalctl != "" && (!cleanAbsolute(cfg.ProjectLogJournalctl) || len(cfg.ProjectLogJournalctl) > 512 || len(cfg.ProjectReleases) == 0 && cfg.ProjectRegistry == "") ||
		(cfg.OperationWorkers != 0 && !cfg.managedOperations()) ||
		(len(cfg.NativeLNMPReleases) != 0 || cfg.hasCertificateOperations()) && !cleanAbsolute(cfg.OperationJournal) ||
		((cfg.hasWorkspaceWrites() || len(cfg.FirewallChanges) != 0 || len(cfg.SiteRecoveryDrills) != 0 || len(cfg.ProjectRuntimes) != 0 ||
			len(cfg.ContainerLifecycles) != 0 || len(cfg.NativeLNMPReleases) != 0 || cfg.hasCertificateOperations() || len(cfg.PVCRecoveries) != 0 || len(cfg.PostgresPITR) != 0 || len(cfg.MySQLPITR) != 0 || len(cfg.KeeperApprovals) != 0 || (len(cfg.ClickHouseRestores) != 0 || len(cfg.CacheAOFRestores) != 0)) && cfg.OperationWorkers == 0) ||
		!validSiteScanSources(cfg.IntegritySources, maxIntegritySources) || !validSiteScanSources(cfg.MalwareSources, maxMalwareSources) || !validTrafficSources(cfg.WebsiteTraffic) || !validProtectionSources(cfg.ProtectionStatuses) || !validMySQLArchiveSources(cfg.MySQLArchiveSources) || !validMySQLInventorySources(cfg.MySQLInventorySources) || !validPostgresWALSources(cfg.PostgresWALSources) || !validPostgresInventorySources(cfg.PostgresInventorySources) ||
		((cfg.managesPostgresRoles() || cfg.managesMySQLDatabases()) && (cfg.OperationWorkers == 0 || !cleanAbsolute(cfg.OperationJournal))) || !validWebsiteCertificateSources(cfg.WebsiteCertificates) || !cfg.resolveWorkspaceReaders() || !validWorkspaceMounts(cfg.Workspaces) {
		return collectorConfig{}, errConfig
	}
	if len(cfg.KubernetesProfiles) > 4 || len(cfg.KubernetesReleases) > 32 || len(cfg.KubernetesInstalls) > 32 ||
		(len(cfg.KubernetesReleases) != 0 || len(cfg.KubernetesInstalls) != 0) && len(cfg.KubernetesProfiles) == 0 {
		return collectorConfig{}, errConfig
	}
	for _, profiles := range [][]string{cfg.KubernetesProfiles, cfg.KubernetesReleases, cfg.KubernetesInstalls} {
		for _, path := range profiles {
			if !cleanAbsolute(path) {
				return collectorConfig{}, errConfig
			}
		}
	}
	if len(cfg.KiriProfiles) > 32 || len(cfg.KiriProfiles) > 0 && (cfg.Docker == nil || cfg.OperationWorkers == 0 || !cleanAbsolute(cfg.OperationJournal)) || len(cfg.ManagedContainers) > 32 || len(cfg.ContainerLifecycles) > maxContainerLifecycleProfiles || len(cfg.FileProfiles) > 16 || len(cfg.ServiceProfiles) > 16 ||
		len(cfg.ProjectReleases) > delivery.MaxProjectReleaseProfiles || len(cfg.ProjectRuntimes) > maxProjectRuntimeProfiles ||
		len(cfg.DatabaseProfiles) > 16 || len(cfg.SiteRecoveryDrills) > maxSiteRecoveryProfiles || len(cfg.PVCRecoveries) > maxPVCRecoveryProfiles || len(cfg.PostgresPITR) > maxPITRProfilesPerEngine || len(cfg.MySQLPITR) > maxPITRProfilesPerEngine || len(cfg.KeeperApprovals) > maxClickHouseRecoveryProfiles || len(cfg.ClickHouseRestores) > maxClickHouseRecoveryProfiles || len(cfg.CacheAOFRestores) > maxCacheAOFRecoveryProfiles || len(cfg.NativeLNMPReleases) > maxNativeLNMPReleases || len(cfg.GatewayProfiles) > 16 || len(cfg.GatewayReleaseProfiles) > maxGatewayReleaseProfiles || (len(cfg.CertificateBindings) > maxCertificateBindings || len(cfg.CertificateAutomation) > maxCertificateBindings || len(cfg.CertificateSelfSigned) > maxCertificateBindings) || len(cfg.ComposeProfiles) > 32 || len(cfg.FirewallScans) > 8 || len(cfg.FirewallChanges) > 8 || len(cfg.QuarantineApprovals) > 16 ||
		len(cfg.PodmanResources) > 8 || len(cfg.DockerResources) > 8 ||
		len(cfg.DockerResources) != 0 && (cfg.OperationWorkers == 0 || !cleanAbsolute(cfg.OperationJournal)) ||
		len(cfg.ComposeProfiles) > 0 && cfg.Docker == nil && len(cfg.PodmanCompose) == 0 || !cfg.validPodmanCompose() {
		return collectorConfig{}, errConfig
	}
	for _, profiles := range [][]string{cfg.KiriProfiles, cfg.ComposeProfiles, cfg.GatewayProfiles, cfg.CertificateBindings, cfg.CertificateAutomation, cfg.CertificateSelfSigned, cfg.NativeLNMPReleases, cfg.NativeLNMPDatabases, cfg.NativeLNMPProvisions, cfg.NativeLNMPReclaimRepositories, cfg.DatabaseProfiles, cfg.SiteRecoveryDrills, cfg.PVCRecoveries, cfg.PostgresPITR, cfg.MySQLPITR, cfg.KeeperApprovals, cfg.ClickHouseRestores, cfg.CacheAOFRestores, cfg.ServiceProfiles, cfg.ProjectReleases,
		cfg.ProjectRuntimes, cfg.ProjectRegistrations, cfg.FileProfiles, cfg.ManagedContainers, cfg.ContainerLifecycles, cfg.FirewallScans, cfg.FirewallChanges, cfg.QuarantineApprovals, cfg.GatewayReleaseProfiles, cfg.PodmanResources, cfg.DockerResources} {
		for _, path := range profiles {
			if !cleanAbsolute(path) {
				return collectorConfig{}, errConfig
			}
		}
	}
	for _, vm := range []*vmSource{cfg.Colima, cfg.Lima} {
		if vm != nil && (!cleanAbsolute(vm.Binary) || !validNames(vm.Names, 32) ||
			vm.ManagedHome != "" && !cleanAbsolute(vm.ManagedHome)) {
			return collectorConfig{}, errConfig
		}
	}
	if !cfg.validContainerSources() || !cfg.RegistryProfiles.valid() || !cfg.validComposeCatalog() {
		return collectorConfig{}, errConfig
	}
	return cfg, nil
}

func (cfg collectorConfig) validContainerSources() bool {
	backends := append([]dockerSource(nil), cfg.ContainerSources...)
	for i := range backends {
		backends[i].Monitor = true
	}
	if cfg.Docker != nil {
		if cfg.Docker.Runtime != "" && cfg.Docker.Runtime != "docker" {
			return false
		}
		backends = append(backends, *cfg.Docker)
	}
	names, engines, sockets := map[string]bool{}, map[string]bool{}, map[string]bool{}
	if len(backends)+len(cfg.ContainerdSources) > 8 {
		return false
	}
	for _, source := range backends {
		switch source.Runtime {
		case "", "docker":
		case "podman":
			if !validSHA(source.EngineID) || source.ColimaProfile != "" {
				return false
			}
		default:
			return false
		}
		if !cleanAbsolute(source.Socket) || !validAssetID.MatchString(source.EngineID) ||
			!validLabel.MatchString(source.Name) || names[source.Name] || engines[source.EngineID] || sockets[source.Socket] {
			return false
		}
		if len(source.Projects) == 0 && (!source.Monitor || len(source.Containers) == 0) ||
			len(source.Projects) > 0 && !validNames(source.Projects, 50) ||
			len(source.Containers) > 0 && !validNames(source.Containers, maxMonitoredContainers) ||
			!source.Monitor && (source.MonitorLogs || len(source.Containers) > 0) {
			return false
		}
		if source.ColimaProfile != "" && (cfg.Colima == nil || !hasName(cfg.Colima.Names, source.ColimaProfile)) {
			return false
		}
		names[source.Name], engines[source.EngineID], sockets[source.Socket] = true, true, true
	}
	bindings := map[string]bool{}
	for _, source := range cfg.ContainerdSources {
		binding := source.identity()
		if !source.valid() || names[source.Name] || bindings[binding] {
			return false
		}
		names[source.Name], bindings[binding] = true, true
	}
	return true
}

func (cfg collectorConfig) monitoredDockerSources() []dockerSource {
	sources := append([]dockerSource(nil), cfg.ContainerSources...)
	if cfg.Docker != nil && cfg.Docker.Monitor {
		sources = append(sources, *cfg.Docker)
	}
	return sources
}

func cleanAbsolute(value string) bool {
	return filepath.IsAbs(value) && filepath.Clean(value) == value && value != "/" && !strings.ContainsRune(value, 0)
}

func validNames(values []string, maximum int) bool {
	if len(values) == 0 || len(values) > maximum {
		return false
	}
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if !validLabel.MatchString(value) || seen[value] {
			return false
		}
		seen[value] = true
	}
	return true
}

func hasName(values []string, name string) bool {
	for _, value := range values {
		if name == value {
			return true
		}
	}
	return false
}

func privateFile(path string, maxBytes int) (_ []byte, retErr error) {
	if !cleanAbsolute(path) {
		return nil, errConfig
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errConfig
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errConfig
	}
	defer func() {
		if err := file.Close(); err != nil {
			retErr = errors.Join(retErr, errConfig)
		}
	}()
	current, err := file.Stat()
	if err != nil || !os.SameFile(info, current) || !current.Mode().IsRegular() || current.Mode().Perm()&0077 != 0 {
		return nil, errConfig
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(maxBytes)+1))
	if err != nil || len(data) == 0 || len(data) > maxBytes {
		return nil, errConfig
	}
	return data, nil
}

func (cfg collectorConfig) hasWorkspaceWrites() bool {
	for _, source := range cfg.Workspaces {
		if len(source.WriteActions) != 0 || source.EditKeyFile != "" || source.AllowRecycle || source.AllowCopy || source.AllowMove || source.AllowArchive {
			return true
		}
	}
	return false
}

func (cfg collectorConfig) hasCertificateOperations() bool {
	return len(cfg.CertificateBindings) != 0 || len(cfg.CertificateAutomation) != 0 || len(cfg.CertificateSelfSigned) != 0
}

func (cfg collectorConfig) managedOperations() bool {
	if len(cfg.KiriProfiles) > 0 || cfg.hasHostDeviceOperations() || cfg.managesPostgresRoles() || cfg.managesMySQLDatabases() {
		return true
	}
	if cfg.OperationWorkers > 0 {
		if len(cfg.NativeLNMPReclaimRepositories) != 0 {
			return true
		}
		for _, mount := range cfg.Workspaces {
			if mount.WriteActions != nil {
				return true
			}
		}
	}
	return cfg.hasWorkspaceWrites() || len(cfg.PodmanResources) != 0 || len(cfg.DockerResources) != 0 || len(cfg.FirewallChanges) != 0 || len(cfg.QuarantineApprovals) != 0 ||
		len(cfg.ManagedContainers) != 0 || len(cfg.ContainerLifecycles) != 0 ||
		len(cfg.FileProfiles) != 0 || len(cfg.ServiceProfiles) != 0 || len(cfg.ProjectReleases) != 0 || cfg.ProjectRegistry != "" || len(cfg.ProjectRuntimes) != 0 || len(cfg.DatabaseProfiles) != 0 || len(cfg.SiteRecoveryDrills) != 0 || len(cfg.PVCRecoveries) != 0 || len(cfg.PostgresPITR) != 0 || len(cfg.MySQLPITR) != 0 || len(cfg.KeeperApprovals) != 0 || (len(cfg.ClickHouseRestores) != 0 || len(cfg.CacheAOFRestores) != 0) || len(cfg.NativeLNMPReleases) != 0 || cfg.NativeLNMPPackageProfile != "" || len(cfg.NativeLNMPDatabases) != 0 || len(cfg.NativeLNMPProvisions) != 0 || cfg.hasCertificateOperations() || len(cfg.GatewayProfiles) != 0 || len(cfg.GatewayReleaseProfiles) != 0 || len(cfg.ComposeProfiles) != 0 || len(cfg.KubernetesReleases) != 0 || len(cfg.KubernetesInstalls) != 0 || cfg.Colima != nil && cfg.Colima.ManagedHome != "" ||
		cfg.Lima != nil && cfg.Lima.ManagedHome != ""
}

func (cfg collectorConfig) hasHostDeviceOperations() bool {
	return cfg.LinuxHost != nil && (len(cfg.LinuxHost.TerminableProcesses) != 0 || len(cfg.LinuxHost.ManagedMounts) != 0)
}

func (cfg collectorConfig) expandedSampleBudget() bool {
	return len(cfg.KubernetesProfiles) != 0 || cfg.Docker != nil && cfg.Docker.CollectStats ||
		cfg.Colima != nil && cfg.Colima.CollectGuestStats || cfg.Lima != nil && cfg.Lima.CollectGuestStats
}

func (cfg collectorConfig) managesPostgresRoles() bool {
	for _, source := range cfg.PostgresInventorySources {
		if len(source.CreatableRoles) > 0 || len(source.Memberships) > 0 || len(source.DatabaseACL) > 0 {
			return true
		}
	}
	return false
}

func (cfg collectorConfig) managesMySQLDatabases() bool {
	for _, source := range cfg.MySQLInventorySources {
		if len(source.CreateDatabases) != 0 || len(source.ACLTargets) != 0 {
			return true
		}
	}
	return false
}
