package assets

import (
	"encoding/csv"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

type assetCSVOptions struct {
	storage            bool
	processors         bool
	memory             bool
	network            bool
	firmware           bool
	chassisHealth      bool
	chassisTemperature bool
}

func readAssetCSVOptions(values url.Values) assetCSVOptions {
	return assetCSVOptions{
		storage:            values.Get("include_storage") == "true",
		processors:         values.Get("include_processors") == "true",
		memory:             values.Get("include_memory") == "true",
		network:            values.Get("include_network") == "true",
		firmware:           values.Get("include_firmware") == "true",
		chassisHealth:      values.Get("include_chassis_health") == "true",
		chassisTemperature: values.Get("include_chassis_temperature") == "true",
	}
}

func WriteAssetCSV(w http.ResponseWriter, r *http.Request, assets []inventory.Asset) error {
	setCSVDownloadHeaders(w)
	out := csv.NewWriter(w)
	values := r.URL.Query()
	kind := provider.Kind(values.Get("kind"))
	options := readAssetCSVOptions(values)
	if err := writeAssetCSVHeader(out, kind, options); err != nil {
		return err
	}
	if err := writeAssetCSVRows(out, kind, options, assets); err != nil {
		return err
	}
	out.Flush()
	return out.Error()
}

func setCSVDownloadHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="assets.csv"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func writeAssetCSVHeader(out *csv.Writer, kind provider.Kind, options assetCSVOptions) error {
	loadBalancers := kind == provider.LoadBalancer
	addresses := kind == provider.ElasticIP || loadBalancers
	snapshots := kind == provider.Snapshot
	volumes := kind == provider.Volume
	databases := kind == provider.DatabaseInstance
	caches := kind == provider.CacheInstance
	clusters := kind == provider.KubernetesCluster
	buckets := kind == provider.ObjectBucket
	columns := models.AssetCSVColumns()
	if addresses {
		columns = append(columns, "public_addresses")
	}
	if snapshots {
		columns = append(columns, "source_volume_id", "snapshot_class", "size_gib")
	}
	if volumes {
		columns = append(columns, "size_gib", "storage_class", "usage", "bootable")
	}
	if kind == provider.BareMetal {
		columns = append(columns, "manufacturer", "model", "processor_count", "core_count", "logical_processor_count", "memory_gib", "health")
		if options.storage {
			columns = append(columns, "storage_subsystem_count", "drive_count", "healthy_drives", "warning_drives", "critical_drives", "raw_capacity_bytes")
		}
		if options.network {
			columns = append(columns, bareMetalNetworkColumns[:]...)
		}
		if options.firmware {
			columns = append(columns, "redfish_version", "bios_version", "bmc_firmware_versions")
		}
		if options.chassisHealth {
			columns = append(columns, bareMetalChassisColumns[:]...)
		}
		if options.chassisTemperature {
			columns = append(columns, bareMetalTemperatureColumns[:]...)
		}
		if options.processors {
			columns = append(columns, bareMetalProcessorColumns[:]...)
		}
		if options.memory {
			columns = append(columns, bareMetalMemoryColumns[:]...)
		}
	}
	if loadBalancers {
		columns = append(columns, "product", "address_type", "dns_name", "private_addresses")
	}
	if databases {
		columns = append(columns, "product", "engine", "engine_version")
	}
	if caches {
		columns = append(columns, "product", "engine", "engine_version", "capacity_mib")
	}
	if clusters {
		columns = append(columns, "product", "cluster_type", "kubernetes_version", "node_count")
	}
	if buckets {
		columns = append(columns, "product", "location", "storage_class", "created_at")
	}
	return out.Write(columns)
}

func writeAssetCSVRows(out *csv.Writer, kind provider.Kind, options assetCSVOptions, assets []inventory.Asset) error {
	loadBalancers := kind == provider.LoadBalancer
	addresses := kind == provider.ElasticIP || loadBalancers
	snapshots := kind == provider.Snapshot
	volumes := kind == provider.Volume
	databases := kind == provider.DatabaseInstance
	caches := kind == provider.CacheInstance
	clusters := kind == provider.KubernetesCluster
	buckets := kind == provider.ObjectBucket
	for _, asset := range assets {
		last := ""
		if asset.LastFullSync != nil {
			last = asset.LastFullSync.UTC().Format(time.RFC3339Nano)
		}
		record := []string{
			models.SafeCSVCell(asset.Account), models.SafeCSVCell(asset.Region), string(asset.Kind), models.SafeCSVCell(asset.ID),
			models.SafeCSVCell(asset.Name), models.SafeCSVCell(asset.Status), asset.State,
			asset.ObservedAt.UTC().Format(time.RFC3339Nano), last,
		}
		if addresses {
			record = append(record, models.SafeCSVCell(strings.Join(asset.PublicAddresses, " ")))
		}
		if snapshots {
			class, size := "", ""
			if asset.Snapshot != nil {
				class = models.SafeCSVCell(asset.Snapshot.Class)
				if asset.Snapshot.SizeGiB != 0 {
					size = strconv.FormatInt(asset.Snapshot.SizeGiB, 10)
				}
			}
			record = append(record, models.SafeCSVCell(asset.ParentID), class, size)
		}
		if volumes {
			size, class, usage, bootable := "", "", "", ""
			if volume := asset.Volume; volume != nil {
				class, usage = models.SafeCSVCell(volume.StorageClass), volume.Usage
				if volume.SizeGiB != nil {
					size = strconv.Itoa(*volume.SizeGiB)
				}
				if volume.Bootable != nil {
					bootable = strconv.FormatBool(*volume.Bootable)
				}
			}
			record = append(record, size, class, usage, bootable)
		}
		if kind == provider.BareMetal {
			record = append(record, bareMetalCSVFields(asset.BareMetal)...)
			if options.storage {
				record = append(record, bareMetalStorageCSVFields(asset.BareMetal)...)
			}
			if options.network {
				record = append(record, bareMetalNetworkCSVFields(asset.BareMetal)...)
			}
			if options.firmware {
				record = append(record, bareMetalFirmwareCSVFields(asset.BareMetal)...)
			}
			if options.chassisHealth {
				record = append(record, bareMetalChassisCSVFields(asset.BareMetal)...)
			}
			if options.chassisTemperature {
				record = append(record, bareMetalTemperatureCSVFields(asset.BareMetal)...)
			}
			if options.processors {
				record = append(record, bareMetalProcessorCSVFields(asset.BareMetal)...)
			}
			if options.memory {
				record = append(record, bareMetalMemoryCSVFields(asset.BareMetal)...)
			}
		}
		if loadBalancers {
			product, addressType, dns, private := "", "", "", ""
			if lb := asset.LoadBalancer; lb != nil {
				product, addressType, dns = lb.Product, lb.AddressType, lb.DNSName
				private = strings.Join(lb.PrivateAddresses, " ")
			}
			record = append(record, models.SafeCSVCell(product), models.SafeCSVCell(addressType), models.SafeCSVCell(dns), models.SafeCSVCell(private))
		}
		if databases {
			product, engine, version := "", "", ""
			if db := asset.Database; db != nil {
				product, engine, version = db.Product, db.Engine, db.Version
			}
			record = append(record, models.SafeCSVCell(product), models.SafeCSVCell(engine), models.SafeCSVCell(version))
		}
		if caches {
			product, engine, version, capacity := "", "", "", ""
			if cache := asset.Cache; cache != nil {
				product, engine, version = cache.Product, cache.Engine, cache.Version
				if cache.CapacityMiB > 0 {
					capacity = strconv.FormatFloat(cache.CapacityMiB, 'f', -1, 64)
				}
			}
			record = append(record, models.SafeCSVCell(product), models.SafeCSVCell(engine), models.SafeCSVCell(version), capacity)
		}
		if clusters {
			product, clusterType, version, nodeCount := "", "", "", ""
			if cluster := asset.Cluster; cluster != nil {
				product, clusterType, version = cluster.Product, cluster.Type, cluster.Version
				if cluster.NodeCount != nil {
					nodeCount = strconv.Itoa(*cluster.NodeCount)
				}
			}
			record = append(record, models.SafeCSVCell(product), models.SafeCSVCell(clusterType), models.SafeCSVCell(version), nodeCount)
		}
		if buckets {
			product, location, class, created := "", "", "", ""
			if bucket := asset.Bucket; bucket != nil {
				product, location, class, created = bucket.Product, bucket.Location, bucket.StorageClass, bucket.CreatedAt.UTC().Format(time.RFC3339Nano)
			}
			record = append(record, models.SafeCSVCell(product), models.SafeCSVCell(location), models.SafeCSVCell(class), created)
		}
		if err := out.Write(record); err != nil {
			return err
		}
	}
	return nil
}

func bareMetalStorageCSVFields(details *provider.BareMetalDetails) []string {
	if details == nil || details.Storage == nil {
		return []string{"", "", "", "", "", ""}
	}
	value := details.Storage
	capacity := ""
	if value.RawCapacityBytes != nil {
		capacity = strconv.FormatUint(*value.RawCapacityBytes, 10)
	}
	return []string{strconv.Itoa(value.SubsystemCount), strconv.Itoa(value.DriveCount), strconv.Itoa(value.HealthyDrives),
		strconv.Itoa(value.WarningDrives), strconv.Itoa(value.CriticalDrives), capacity}
}

func bareMetalCSVFields(details *provider.BareMetalDetails) []string {
	if details == nil {
		return []string{"", "", "", "", "", "", ""}
	}
	fields := []string{models.SafeCSVCell(details.Manufacturer), models.SafeCSVCell(details.Model)}
	for _, count := range []*int{details.ProcessorCount, details.CoreCount, details.LogicalProcessorCount} {
		value := ""
		if count != nil {
			value = strconv.Itoa(*count)
		}
		fields = append(fields, value)
	}
	memory := ""
	if details.MemoryGiB != nil {
		memory = strconv.FormatFloat(*details.MemoryGiB, 'f', -1, 64)
	}
	return append(fields, memory, details.Health)
}
