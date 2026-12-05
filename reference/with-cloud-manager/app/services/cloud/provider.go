package cloud

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/awsec2"
	"with-cloud-manager/internal/provider/openstack"
	"with-cloud-manager/internal/provider/publiccloud"
)

type OpenStackProfile struct {
	Ref string `json:"credential_ref"`
	openstack.Config
}

func LoadPrivateProfile(path string, profile any) error {
	return LoadPrivateProfileWithin(path, profile, 32<<10)
}

func LoadPrivateProfileWithin(path string, profile any, maxProfile int64) error {
	f, err := os.Open(path)
	if err != nil {
		return errors.New("cannot open profile")
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > maxProfile {
		return errors.New("profile must be a private regular file within the size limit")
	}
	reader := &io.LimitedReader{R: f, N: maxProfile + 1}
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(profile); err != nil {
		return errors.New("invalid profile")
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF || reader.N == 0 {
		return errors.New("invalid profile")
	}
	return nil
}

type AWSProfile struct {
	Ref string `json:"credential_ref"`
	awsec2.Config
}

type PublicCloudProfile struct {
	Ref                       string            `json:"credential_ref"`
	CredentialRevision        int64             `json:"credential_revision,omitempty"`
	KubernetesWorkloads       map[string]string `json:"kubernetes_workloads,omitempty"`
	KubernetesWorkloadWriters map[string]string `json:"kubernetes_workload_writers,omitempty"`
	KubernetesRestartWriters  map[string]string `json:"kubernetes_restart_writers,omitempty"`
	publiccloud.Config
}

type inventoryReader interface {
	provider.Discovery
	Identity() string
}

// MatchesCredential permits existing unversioned profiles during deployment migration.
func (p PublicCloudProfile) MatchesCredential(ref string, revision int64) bool {
	return ref != "" && p.Ref == ref && (p.CredentialRevision == 0 || (p.CredentialRevision > 0 && p.CredentialRevision == revision))
}

func RunOpenStack(parent context.Context, db *sql.DB, args []string, path string, httpClient *http.Client) error {
	var profile OpenStackProfile
	if err := LoadPrivateProfile(path, &profile); err != nil {
		return err
	}
	return runInventoryCommand(parent, db, args, openstack.Name, profile.Ref,
		func(ctx context.Context, connection inventoryConnection) (inventoryReader, error) {
			return openstack.ConnectWithReadBudget(ctx, profile.Config, httpClient, connection.beforeRead("", profile.Identity()))
		})
}

func RunAWS(parent context.Context, db *sql.DB, args []string, path string) error {
	var profile AWSProfile
	if err := LoadPrivateProfile(path, &profile); err != nil {
		return err
	}
	return runInventoryCommand(parent, db, args, awsec2.Name, profile.Ref,
		func(ctx context.Context, connection inventoryConnection) (inventoryReader, error) {
			remote, err := profile.RemoteIdentity()
			if err != nil {
				return nil, err
			}
			return awsec2.ConnectWithReadBudget(ctx, profile.Config, nil, connection.beforeRead(profile.Region, remote))
		})
}

func RunPublicCloud(parent context.Context, db *sql.DB, args []string, name, path string, transport http.RoundTripper) error {
	var profile PublicCloudProfile
	if err := LoadPrivateProfile(path, &profile); err != nil {
		return err
	}
	if strings.HasSuffix(args[0], "-cluster-workloads") {
		return runClusterWorkloadRefresh(parent, db, args, name, profile)
	}
	return runInventoryCommand(parent, db, args, name, profile.Ref,
		func(ctx context.Context, connection inventoryConnection) (inventoryReader, error) {
			binding := connection.binding
			revision := binding.Revision
			if len(args) == 3 && binding.Mode == "pending" {
				revision++
			}
			if !profile.MatchesCredential(binding.CredentialRef, revision) {
				return nil, &provider.Failure{Kind: provider.Unauthorized}
			}
			return publiccloud.ConnectWithReadBudget(ctx, name, profile.Config, transport,
				connection.beforeRead(profile.identityRegion(), profile.RemoteIdentity(name)))
		})
}

func (p PublicCloudProfile) identityRegion() string {
	if len(p.Regions) == 0 {
		return ""
	}
	return p.Regions[0]
}

func PublicCloudCommand(command string) (name, variable string) {
	switch command {
	case "verify-tencent", "scan-tencent", "refresh-tencent-load-balancer", "refresh-tencent-database-backups", "refresh-tencent-cache-backups", "refresh-tencent-dns-zone", "refresh-tencent-cluster-node-pools", "refresh-tencent-cluster-workloads",
		"refresh-tencent-bucket-versioning", "refresh-tencent-bucket-encryption", "refresh-tencent-bucket-acl", "refresh-tencent-bucket-replication", "refresh-tencent-bucket-lifecycle", "refresh-tencent-bucket-retention", "refresh-tencent-database-restore-windows":
		return provider.TencentCVM, "CLOUD_MANAGER_TENCENT_PROFILE"
	case "verify-alibaba", "scan-alibaba", "refresh-alibaba-load-balancer", "refresh-alibaba-database-backups", "refresh-alibaba-cache-backups", "refresh-alibaba-dns-zone", "refresh-alibaba-cluster-node-pools", "refresh-alibaba-cluster-workloads",
		"refresh-alibaba-bucket-versioning", "refresh-alibaba-bucket-encryption", "refresh-alibaba-bucket-acl", "refresh-alibaba-bucket-replication", "refresh-alibaba-bucket-lifecycle", "refresh-alibaba-bucket-retention", "refresh-alibaba-bucket-public-access-block", "refresh-alibaba-database-restore-windows":
		return provider.AlibabaECS, "CLOUD_MANAGER_ALIBABA_PROFILE"
	case "verify-huawei", "scan-huawei", "refresh-huawei-load-balancer", "refresh-huawei-database-backups", "refresh-huawei-cache-backups", "refresh-huawei-dns-zone", "refresh-huawei-cluster-node-pools", "refresh-huawei-cluster-workloads",
		"refresh-huawei-bucket-versioning", "refresh-huawei-bucket-encryption", "refresh-huawei-bucket-acl", "refresh-huawei-bucket-replication", "refresh-huawei-bucket-lifecycle", "refresh-huawei-bucket-retention", "refresh-huawei-bucket-public-access-block", "refresh-huawei-database-restore-windows":
		return provider.HuaweiECS, "CLOUD_MANAGER_HUAWEI_PROFILE"
	default:
		return "", ""
	}
}

func runInventoryCommand(parent context.Context, db *sql.DB, args []string, providerName, reference string, connect connectReader) error {
	verify := len(args) == 3
	refreshLoadBalancer := args[0] == "refresh-tencent-load-balancer" || args[0] == "refresh-alibaba-load-balancer" || args[0] == "refresh-huawei-load-balancer"
	refreshCacheBackups := strings.HasSuffix(args[0], "-cache-backups")
	refreshDatabaseBackups := strings.HasSuffix(args[0], "-database-backups")
	refreshDatabaseRestoreWindows := strings.HasSuffix(args[0], "-database-restore-windows")
	refreshDNS := strings.HasPrefix(args[0], "refresh-") && strings.HasSuffix(args[0], "-dns-zone")
	refreshVersioning := strings.HasSuffix(args[0], "-bucket-versioning")
	refreshEncryption := strings.HasSuffix(args[0], "-bucket-encryption")
	refreshRetention := strings.HasSuffix(args[0], "-bucket-retention")
	refreshLifecycle := strings.HasSuffix(args[0], "-bucket-lifecycle")
	refreshReplication := strings.HasSuffix(args[0], "-bucket-replication")
	refreshACL := strings.HasSuffix(args[0], "-bucket-acl")
	refreshPublicAccessBlock := strings.HasSuffix(args[0], "-bucket-public-access-block")
	refreshCluster := strings.HasPrefix(args[0], "refresh-") && strings.HasSuffix(args[0], "-cluster-node-pools")
	var kind provider.Kind
	var region string
	if refreshDNS {
		kind, region = provider.DNSZone, provider.DNSGlobalScope
	} else if refreshVersioning || refreshEncryption || refreshRetention || refreshLifecycle || refreshReplication || refreshACL || refreshPublicAccessBlock {
		kind, region = provider.ObjectBucket, provider.ObjectBucketGlobalScope
	} else if !verify {
		kind, region = provider.Kind(args[4]), args[3]
		if refreshLoadBalancer {
			kind = provider.LoadBalancer
		}
		if refreshCacheBackups {
			kind = provider.CacheInstance
		}
		if refreshDatabaseBackups || refreshDatabaseRestoreWindows {
			kind = provider.DatabaseInstance
		}
		if refreshCluster {
			kind = provider.KubernetesCluster
		}
		if region == "-" {
			region = ""
		}
		if !kind.Valid() || (kind == provider.Region) != (region == "") ||
			(kind == provider.DNSZone && region != provider.DNSGlobalScope) ||
			(kind == provider.ObjectBucket && region != provider.ObjectBucketGlobalScope) {
			return errors.New("invalid provider resource scope")
		}
	}
	ctx, cancel := context.WithTimeout(parent, 9*time.Minute)
	defer cancel()
	tenant, account := args[1], args[2]
	admin := identity.NewStore(db)
	binding, err := admin.CloudAccountBinding(ctx, tenant, account)
	if err != nil || reference == "" || binding.Provider != providerName || binding.CredentialRef != reference {
		return errors.New("provider account or credential binding unavailable")
	}
	if !verify && (binding.RemoteIdentity == "" || binding.Mode == "pending") {
		return errors.New("provider account requires verification")
	}
	key := inventory.Key{Tenant: tenant, Account: account, Region: region, Kind: kind}
	store := inventory.NewStore(db)
	connection := inventoryConnection{store: store, key: key, binding: binding}
	if !verify && len(args) == 5 && strings.HasPrefix(args[0], "scan-") {
		return connection.scan(ctx, connect)
	}
	client, err := connection.connect(ctx, connect)
	if err != nil {
		return err
	}
	if verify {
		if err := admin.VerifyCloudAccount(ctx, tenant, account, binding, client.Identity()); err != nil {
			return errors.New("cannot verify provider account")
		}
		return nil
	}
	if refreshVersioning {
		reader, ok := client.(provider.BucketVersioningReader)
		if !ok {
			return &provider.Failure{Kind: provider.Unsupported}
		}
		return inventoryCommandError(store.RefreshBucketVersioning(ctx, key, args[3], binding.Revision, reader))
	}
	if refreshEncryption {
		reader, ok := client.(provider.BucketEncryptionReader)
		if !ok {
			return &provider.Failure{Kind: provider.Unsupported}
		}
		return inventoryCommandError(store.RefreshBucketEncryption(ctx, key, args[3], binding.Revision, reader))
	}
	if refreshRetention {
		reader, ok := client.(provider.BucketRetentionReader)
		if !ok {
			return &provider.Failure{Kind: provider.Unsupported}
		}
		return inventoryCommandError(store.RefreshBucketRetention(ctx, key, args[3], binding.Revision, reader))
	}
	if refreshLifecycle {
		reader, ok := client.(provider.BucketLifecycleReader)
		if !ok {
			return &provider.Failure{Kind: provider.Unsupported}
		}
		return inventoryCommandError(store.RefreshBucketLifecycle(ctx, key, args[3], binding.Revision, reader))
	}
	if refreshReplication {
		reader, ok := client.(provider.BucketReplicationReader)
		if !ok {
			return &provider.Failure{Kind: provider.Unsupported}
		}
		return inventoryCommandError(store.RefreshBucketReplication(ctx, key, args[3], binding.Revision, reader))
	}
	if refreshACL {
		reader, ok := client.(provider.BucketACLReader)
		if !ok {
			return &provider.Failure{Kind: provider.Unsupported}
		}
		return inventoryCommandError(store.RefreshBucketACL(ctx, key, args[3], binding.Revision, reader))
	}
	if refreshPublicAccessBlock {
		reader, ok := client.(provider.BucketPublicAccessBlockReader)
		if !ok {
			return &provider.Failure{Kind: provider.Unsupported}
		}
		return inventoryCommandError(store.RefreshBucketPublicAccessBlock(ctx, key, args[3], binding.Revision, reader))
	}
	if refreshCacheBackups {
		reader, ok := client.(provider.CacheBackupReader)
		if !ok {
			return &provider.Failure{Kind: provider.Unsupported}
		}
		return inventoryCommandError(store.RefreshCacheBackups(ctx, key, args[4], binding.Revision, reader))
	}
	if refreshDatabaseBackups {
		reader, ok := client.(provider.DatabaseBackupReader)
		if !ok {
			return &provider.Failure{Kind: provider.Unsupported}
		}
		return inventoryCommandError(store.RefreshDatabaseBackups(ctx, key, args[4], binding.Revision, reader))
	}
	if refreshDatabaseRestoreWindows {
		reader, ok := client.(provider.DatabaseRestoreWindowReader)
		if !ok {
			return &provider.Failure{Kind: provider.Unsupported}
		}
		return inventoryCommandError(store.RefreshDatabaseRestoreWindows(ctx, key, args[4], binding.Revision, reader))
	}
	if refreshDNS {
		reader, ok := client.(provider.DNSRecordReader)
		if !ok {
			return &provider.Failure{Kind: provider.Unsupported}
		}
		err := store.RefreshDNSRecords(ctx, key, args[3], binding.Revision, reader)
		return inventoryCommandError(err)
	}
	if refreshLoadBalancer {
		reader, ok := client.(provider.LoadBalancerConfigurationReader)
		if !ok {
			return &provider.Failure{Kind: provider.Unsupported}
		}
		request := provider.LoadBalancerConfigurationRequest{ID: args[4], IncludeBackends: len(args) == 6 && args[5] == "--include-backends"}
		err := store.RefreshLoadBalancerConfiguration(ctx, key, request, binding.Revision, reader)
		return inventoryCommandError(err)
	}
	if refreshCluster {
		reader, ok := client.(provider.ClusterNodePoolReader)
		if !ok {
			return &provider.Failure{Kind: provider.Unsupported}
		}
		err := store.RefreshClusterNodePools(ctx, key, args[4], binding.Revision, reader)
		return inventoryCommandError(err)
	}
	if len(args) == 6 {
		observer, ok := client.(provider.Observer)
		if !ok || !PublicCloudMissingKind(kind) {
			return &provider.Failure{Kind: provider.Unsupported}
		}
		_, err := store.ConfirmMissingWithCredentialRevision(ctx, key, args[5], binding.Revision, observer)
		return err
	}
	return inventory.ErrInvalidQuery
}

func ScanInventoryPages(ctx context.Context, store inventory.Store, claim inventory.Claim, client provider.Discovery) error {
	for {
		next, done, err := store.ScanPage(ctx, claim, client)
		if err != nil {
			releaseErr := yieldInventoryClaim(ctx, store, claim)
			var failure *provider.Failure
			var deferred *provider.InventoryReadDeferred
			if !errors.Is(err, inventory.ErrStale) && !errors.As(err, &failure) && (!errors.As(err, &deferred) || releaseErr != nil) {
				err = errors.New("provider inventory checkpoint failed")
			}
			if releaseErr != nil {
				err = errors.Join(err, releaseErr)
			}
			return err
		}
		if done {
			return nil
		}
		claim = next
	}
}

func PublicCloudMissingKind(kind provider.Kind) bool {
	switch kind {
	case provider.LoadBalancer, provider.DatabaseInstance, provider.ObjectBucket, provider.CacheInstance, provider.KubernetesCluster:
		return true
	default:
		return false
	}
}

func inventoryCommandError(err error) error {
	var failure *provider.Failure
	if err != nil && !errors.As(err, &failure) && !errors.Is(err, inventory.ErrStale) && !errors.Is(err, inventory.ErrInvalidQuery) {
		return inventory.ErrUnavailable
	}
	return err
}
