package assets

import "github.com/birdordev/plumego/x/openapi"

func InventoryReadOpenAPI(readAuth []openapi.SecurityRequirement) (list, history, export, topology openapi.Op) {
	list = openapi.Op{
		OperationID: "listProjectAssets",
		Security:    readAuth,
		Responses: map[string]openapi.Response{
			"200": {Description: "A page of project-visible assets and a continuation cursor. Instances may include the vendor instance_type. Redfish assets may include bare_metal hardware and health. Optional bare_metal.storage reports physical-drive totals, known health counts and raw_capacity_bytes as a decimal string when complete. Optional bare_metal.network reports host Ethernet link-state counts and speeds. Optional bare_metal.firmware reports Redfish protocol, BIOS and BMC versions. Optional bare_metal.processors reports CPU presence, health coverage and reported fault sockets. Optional bare_metal.memory includes module health and capacity coverage plus verified numeric fault locations. Optional bare_metal.chassis_health.temperature_sensors reports temperature sensor health, unclassified and measured counts, and an optional whole-degree maximum in Celsius. Allocated elastic IPs include public_addresses. Volumes may include volume capacity, storage class, usage and bootable information. Volume snapshots include parent_id and known snapshot.class and snapshot.size_gib. Load balancers include the load_balancer product, address type, known domain names and private addresses, and may return multiple public addresses. Managed databases include the database_instance product, engine and known version. Object buckets include the object_bucket product, actual region, available storage classes and creation time. Managed caches include the cache_instance product, engine, known version and capacity. Kubernetes clusters include the kubernetes_cluster product, type, known version and node count."},
			"400": {Description: "Invalid query parameter or cursor"},
			"401": {Description: "Missing, invalid, expired or revoked service credential"},
			"403": {Description: "Project not accessible"},
			"503": {Description: "Asset store unavailable"},
		},
	}
	for _, name := range []string{"account", "region", "kind"} {
		list.Params = append(list.Params, openapi.Param{Name: name, In: "query", Schema: openapi.String})
	}
	list.Params = append(list.Params,
		openapi.Param{Name: "q", In: "query", Description: "Asset text search, including reported Redfish, BIOS and BMC versions for bare-metal assets", Schema: openapi.String},
		openapi.Param{Name: "ownership", In: "query", Description: "Current source: account, manual, remote_project, tag_rule, pending, security_group or source_volume", Schema: openapi.String},
		openapi.Param{Name: "cursor", In: "query", Schema: openapi.String},
		openapi.Param{Name: "limit", In: "query", Schema: openapi.Integer})
	history = list
	history.OperationID = "listProjectAssetChanges"
	history.Responses = map[string]openapi.Response{}
	for status, response := range list.Responses {
		history.Responses[status] = response
	}
	history.Responses["200"] = openapi.Response{Description: "A page of project-visible asset differences and a continuation cursor, including applicable before and after instance types, bare-metal hardware, health and firmware, public addresses, volume attributes, snapshot attributes, load balancer details, managed database, object bucket, managed cache or Kubernetes cluster details."}
	export = list
	export.OperationID = "exportProjectAssets"
	export.Params = append(export.Params[:5:5],
		openapi.Param{Name: "include_storage", In: "query", Schema: openapi.Boolean,
			Description: "With kind=bare-metal, appends physical drive counts, known health counts and exact raw capacity in bytes"},
		openapi.Param{Name: "include_network", In: "query", Schema: openapi.Boolean,
			Description: "With kind=bare-metal, appends host Ethernet interface counts by link state and the reported LinkUp speed sum in Mbps when complete"},
		openapi.Param{Name: "include_firmware", In: "query", Schema: openapi.Boolean,
			Description: "With kind=bare-metal, appends reported Redfish protocol, BIOS and BMC firmware versions"},
		openapi.Param{Name: "include_chassis_health", In: "query", Schema: openapi.Boolean,
			Description: "With kind=bare-metal, appends verified chassis coverage and reported fan and power supply counts by health"},
		openapi.Param{Name: "include_chassis_temperature", In: "query", Schema: openapi.Boolean,
			Description: "With kind=bare-metal, appends verified chassis temperature sensor counts by health, unclassified and measured counts, and the rounded maximum in Celsius"},
		openapi.Param{Name: "include_processors", In: "query", Schema: openapi.Boolean,
			Description: "With kind=bare-metal, appends processor collection coverage, CPU health counts and reported fault sockets"},
		openapi.Param{Name: "include_memory", In: "query", Schema: openapi.Boolean,
			Description: "With kind=bare-metal, appends memory-module coverage, health counts, installed MiB when complete, and verified numeric fault locations"})
	export.Responses = map[string]openapi.Response{}
	for status, response := range list.Responses {
		export.Responses[status] = response
	}
	export.Responses["200"] = openapi.Response{Description: "Filtered assets as CSV. kind=elastic-ip appends public_addresses. kind=snapshot appends source_volume_id, snapshot_class and size_gib. kind=volume appends size_gib, storage_class, usage and bootable. kind=bare-metal appends manufacturer, model, processor_count, core_count, logical_processor_count, memory_gib and health. kind=load-balancer appends public addresses, product, address type, domain names and private addresses. kind=database-instance appends product, engine, engine_version. kind=object-bucket appends product, location, storage_class and created_at. kind=cache-instance appends product, engine, engine_version and capacity_mib. kind=kubernetes-cluster appends product, cluster_type, kubernetes_version and node_count.",
		Content: map[string]openapi.MediaType{"text/csv": {Schema: openapi.String}}}
	export.Responses["422"] = openapi.Response{Description: "Matching assets exceed the single-export limit"}
	topology = list
	topology.OperationID = "listProjectAssetTopology"
	topology.Summary = "List inventoried resources and their links, at most 50 source resources per page"
	return list, history, export, topology
}
