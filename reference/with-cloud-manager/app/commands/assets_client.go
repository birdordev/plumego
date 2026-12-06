package commands

import (
	"context"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const assetsUsage = `usage: cloud-manager assets {list,changes,topology,export} TENANT PROJECT
  [--account ACCOUNT] [--region REGION] [--kind KIND] [--ownership SOURCE] [--q TEXT]
  list, changes and topology also accept --limit COUNT and --cursor CURSOR
  cloud-manager assets export-large TENANT PROJECT --output FILE [--account ACCOUNT] [--region REGION] [--kind KIND] [--ownership SOURCE] [--q TEXT]
  export and export-large accept --include-storage, --include-processors, --include-memory, --include-network, --include-firmware, --include-chassis-health and --include-chassis-temperature with --kind bare-metal
  cloud-manager assets assign-ownership TENANT PROJECT ASSET --account ACCOUNT --kind KIND --target-project PROJECT --revision VERSION [--region REGION]
  cloud-manager assets power-drift TENANT PROJECT [--account ACCOUNT] [--region REGION] [--limit COUNT] [--cursor CURSOR]
  cloud-manager assets {database-backups,cache-backups} TENANT PROJECT ASSET --account ACCOUNT --region REGION [--limit COUNT] [--offset OFFSET --observed-at TIME]
  cloud-manager assets cache-recovery-sources TENANT PROJECT ASSET --account ACCOUNT --region REGION [--limit COUNT] [--cursor CURSOR]
  cloud-manager assets database-restore-windows TENANT PROJECT ASSET --account ACCOUNT --region REGION
  cloud-manager assets {bucket-acl,bucket-public-access-block,bucket-replication,bucket-lifecycle,bucket-retention} TENANT PROJECT BUCKET --account ACCOUNT
  cloud-manager assets cluster-workload-status TENANT PROJECT CLUSTER --account ACCOUNT --region REGION
  cloud-manager assets {cluster-nodes,cluster-claims,cluster-services,cluster-ingresses,cluster-namespace-policies,cluster-workload-policies,cluster-network-policies,cluster-storage-classes,cluster-volume-snapshots,cluster-workloads} TENANT PROJECT CLUSTER --account ACCOUNT --region REGION [--limit COUNT] [--offset OFFSET --snapshot SNAPSHOT]`

func RunAssetsClient(ctx context.Context, args []string, address, token string, output io.Writer, transport http.RoundTripper) error {
	usage := errors.New(assetsUsage)
	if len(args) < 3 || !models.ValidRequestSegment(args[1]) || !models.ValidRequestSegment(args[2]) {
		return usage
	}
	if args[0] == "assign-ownership" {
		return runAssetAssignment(ctx, args, address, token, output, transport)
	}
	if args[0] == "database-backups" || args[0] == "database-restore-windows" || args[0] == "cache-backups" || args[0] == "cache-recovery-sources" {
		return runBackupSnapshotClient(ctx, args, address, token, output, transport)
	}
	if args[0] == "cluster-workload-status" {
		return runClusterWorkloadStatusClient(ctx, args, address, token, output, transport)
	}
	if args[0] == "cluster-workloads" {
		return runClusterPageClient(ctx, args, address, token, output, transport, "workloads", provider.MaxClusterWorkloads)
	}
	if args[0] == "cluster-nodes" {
		return runClusterPageClient(ctx, args, address, token, output, transport, "nodes", provider.MaxClusterNodes)
	}
	if args[0] == "cluster-namespace-policies" {
		return runClusterPageClient(ctx, args, address, token, output, transport, "namespace-policies", provider.MaxClusterNamespacePolicies)
	}
	if args[0] == "cluster-volume-snapshots" {
		return runClusterPageClient(ctx, args, address, token, output, transport, "volume-snapshots", provider.MaxClusterVolumeSnapshots)
	}
	if args[0] == "cluster-storage-classes" {
		return runClusterPageClient(ctx, args, address, token, output, transport, "storage-classes", provider.MaxClusterStorageClasses)
	}
	if args[0] == "cluster-network-policies" {
		return runClusterPageClient(ctx, args, address, token, output, transport, "network-policies", provider.MaxClusterNetworkPolicies)
	}
	if args[0] == "cluster-workload-policies" {
		return runClusterPageClient(ctx, args, address, token, output, transport, "workload-policies", provider.MaxClusterWorkloadPolicies)
	}
	if args[0] == "cluster-ingresses" {
		return runClusterPageClient(ctx, args, address, token, output, transport, "ingresses", provider.MaxClusterIngresses)
	}
	if args[0] == "cluster-services" {
		return runClusterPageClient(ctx, args, address, token, output, transport, "services", provider.MaxClusterServices)
	}
	if args[0] == "cluster-claims" {
		return runClusterPageClient(ctx, args, address, token, output, transport, "claims", provider.MaxClusterClaims)
	}
	switch args[0] {
	case "bucket-acl", "bucket-public-access-block", "bucket-replication", "bucket-lifecycle", "bucket-retention":
		return runBucketSettingClient(ctx, args, address, token, output, transport)
	}
	command := args[0]
	maximum, cursorLimit := 200, 4096
	switch command {
	case "list", "export", models.AssetExportLargePath, "power-drift":
	case "changes":
		cursorLimit = 1024
	case "topology":
		maximum = 50
	default:
		return usage
	}
	flags := flag.NewFlagSet("assets "+command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	account, region := flags.String("account", "", ""), flags.String("region", "", "")
	var kind, search, ownership string
	if command != "power-drift" {
		flags.StringVar(&kind, "kind", "", "")
		flags.StringVar(&search, "q", "", "")
		flags.StringVar(&ownership, "ownership", "", "")
	}
	var limit int
	var cursor, outputPath string
	var includeStorage, includeProcessors, includeMemory, includeNetwork, includeFirmware, includeChassisHealth, includeChassisTemperature bool
	largeExport := command == models.AssetExportLargePath
	export := command == "export" || largeExport
	if export {
		flags.BoolVar(&includeStorage, "include-storage", false, "")
		flags.BoolVar(&includeProcessors, "include-processors", false, "")
		flags.BoolVar(&includeMemory, "include-memory", false, "")
		flags.BoolVar(&includeNetwork, "include-network", false, "")
		flags.BoolVar(&includeFirmware, "include-firmware", false, "")
		flags.BoolVar(&includeChassisHealth, "include-chassis-health", false, "")
		flags.BoolVar(&includeChassisTemperature, "include-chassis-temperature", false, "")
	}
	if largeExport {
		flags.StringVar(&outputPath, "output", "", "")
	}
	if !export {
		flags.IntVar(&limit, "limit", 50, "")
		flags.StringVar(&cursor, "cursor", "", "")
	}
	if flags.Parse(args[3:]) != nil || flags.NArg() != 0 ||
		(kind != "" && !provider.Kind(kind).Valid()) || !inventory.ValidOwnershipFilter(ownership) ||
		((includeStorage || includeProcessors || includeMemory || includeNetwork || includeFirmware || includeChassisHealth || includeChassisTemperature) && provider.Kind(kind) != provider.BareMetal) ||
		(largeExport && (outputPath == "" || outputPath == "-")) ||
		(!export && (limit < 1 || limit > maximum || len(cursor) > cursorLimit)) {
		return usage
	}
	query := make(url.Values)
	for key, value := range map[string]string{"account": *account, "region": *region, "kind": kind, "q": search, "ownership": ownership} {
		if len(value) > 256 || strings.ContainsRune(value, 0) {
			return usage
		}
		if value != "" {
			query.Set(key, value)
		}
	}
	if limit != 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	if includeStorage {
		query.Set("include_storage", "true")
	}
	if includeProcessors {
		query.Set("include_processors", "true")
	}
	if includeMemory {
		query.Set("include_memory", "true")
	}
	if includeNetwork {
		query.Set("include_network", "true")
	}
	if includeFirmware {
		query.Set("include_firmware", "true")
	}
	if includeChassisHealth {
		query.Set("include_chassis_health", "true")
	}
	if includeChassisTemperature {
		query.Set("include_chassis_temperature", "true")
	}
	base, err := projecthttp.BaseURL(address)
	if err != nil {
		return err
	}
	target := base.JoinPath("v1", "tenants", url.PathEscape(args[1]), "projects", url.PathEscape(args[2]), "assets")
	switch command {
	case "power-drift":
		target = target.JoinPath("instances", command)
	case "list":
	default:
		target = target.JoinPath(command)
	}
	target.RawQuery = query.Encode()
	if largeExport {
		return downloadLargeAssetExport(ctx, target, token, outputPath, transport)
	}
	return projecthttp.Run(ctx, projecthttp.Request{Target: target, Method: http.MethodGet, Status: http.StatusOK,
		CSV: export, ResponseLimit: 16 << 20}, token, nil, output, transport)
}
