package assets

import (
	"github.com/birdordev/plumego/x/openapi"
)

func ClusterNodesOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	resources := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"cpu": openapi.String, "memory": openapi.String, "pods": openapi.String, "ephemeral_storage": openapi.String,
	}}
	conditions := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"memory_pressure": openapi.String, "disk_pressure": openapi.String, "pid_pressure": openapi.String,
		"network_unavailable": openapi.String,
	}}
	item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"uid": openapi.String, "name": openapi.String, "ready": openapi.String,
		"unschedulable": openapi.Boolean, "kubelet_version": openapi.String, "capacity": resources, "allocatable": resources,
		"conditions": conditions,
	}}
	op := clusterSnapshotOpenAPI("readProjectClusterNodes", "nodes", "nodes", item, readAuth)
	ok := op.Responses["200"]
	ok.Description += ". Reported conditions are True, False or Unknown. Unreported conditions are omitted."
	op.Responses["200"] = ok
	return op
}

func ClusterNodePoolsOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	pool := openapi.Schema{
		Type: "object", Properties: map[string]openapi.Schema{
			"id": openapi.String, "name": openapi.String, "type": openapi.String, "status": openapi.String,
			"current_nodes": openapi.Integer, "desired_nodes": openapi.Integer, "min_nodes": openapi.Integer,
			"max_nodes": openapi.Integer, "autoscaling": openapi.Boolean,
		},
	}
	return clusterSnapshotOpenAPI("readProjectClusterNodePools", "node pools", "node_pools", pool, readAuth)
}

func ClusterWorkloadsOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	stamp := openapi.Schema{Type: "string", Format: "date-time"}
	workload := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"uid": openapi.String, "namespace": openapi.String, "kind": openapi.String, "name": openapi.String,
		"desired": openapi.Integer, "ready": openapi.Integer, "active": openapi.Integer,
		"succeeded": openapi.Integer, "failed": openapi.Integer, "suspended": openapi.Boolean,
		"generation": openapi.String, "rollout_state": openapi.String,
		"job": {Type: "object", Properties: map[string]openapi.Schema{
			"state": openapi.String, "finished_at": stamp, "failure_code": openapi.String, "scheduled_at": stamp,
			"cron_job": {Type: "object", Properties: map[string]openapi.Schema{"uid": openapi.String, "name": openapi.String}},
		}},
		"cron_job": {Type: "object", Properties: map[string]openapi.Schema{
			"schedule": openapi.String, "time_zone": openapi.String, "concurrency_policy": openapi.String,
			"starting_deadline_seconds": openapi.String, "last_scheduled_at": stamp, "last_successful_at": stamp,
			"latest_run": {Type: "object", Properties: map[string]openapi.Schema{"state": openapi.String, "job_uid": openapi.String}},
		}},
	}}
	return clusterSnapshotOpenAPI("readProjectClusterWorkloads", "workloads", "workloads", workload, readAuth)
}

func ClusterWorkloadStatusOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	stamp := openapi.Schema{Type: "string", Format: "date-time"}
	report := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"as_of": stamp,
		"state": openapi.String,
		"cluster_version": {Type: "object", Properties: map[string]openapi.Schema{
			"version": openapi.String, "observed_at": stamp,
		}},
		"snapshot": {Type: "object", Properties: map[string]openapi.Schema{
			"id": {Type: "string", Format: "uuid"}, "total": openapi.Integer, "observed_at": stamp, "watch_round_started_at": stamp,
		}},
		"watch": {Type: "object", Properties: map[string]openapi.Schema{
			"schedule_id": openapi.String, "provider": openapi.String,
			"enabled": openapi.Boolean, "failures": openapi.Integer, "freshness_window_seconds": openapi.Integer,
			"last_outcome": openapi.String, "last_finished_at": stamp,
		}},
	}}
	return openapi.Op{
		OperationID: "readProjectClusterWorkloadStatus", Security: readAuth,
		Summary: "Observe workload snapshot availability and continuous watch status for a visible Kubernetes cluster",
		Params: []openapi.Param{
			{Name: "account", In: "query", Required: true, Schema: openapi.String},
			{Name: "region", In: "query", Required: true, Schema: openapi.String},
		},
		Responses: map[string]openapi.Response{
			"200": {Description: "Cluster workload status. State is not_configured, paused, pending, observing, retrying, or stale. Cluster version comes from the last provider inventory observation, when available. Snapshot content is visible under the current credential revision. Watch round timestamps and outcomes are scoped to the current activation. Re-enabling the watch returns pending until a new round finishes.", Content: map[string]openapi.MediaType{
				"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"data": report}}},
			}},
			"400": {Description: "invalid query parameters"}, "401": {Description: "invalid service credentials"},
			"403": {Description: "project not accessible"}, "404": {Description: "parent cluster not visible"},
			"503": {Description: "asset storage unavailable"},
		},
	}
}

func clusterSnapshotOpenAPI(operation, label, field string, item openapi.Schema, auth []openapi.SecurityRequirement) openapi.Op {
	page := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"snapshot": {Type: "string", Format: "uuid"}, "observed_at": {Type: "string", Format: "date-time"},
		field: {Type: "array", Items: &item}, "total": openapi.Integer, "next_offset": openapi.Integer,
	},
	}
	return openapi.Op{
		OperationID: operation, Security: auth, Summary: "Paginated snapshot of the Kubernetes cluster's complete " + label,
		Params: []openapi.Param{
			{Name: "account", In: "query", Required: true, Schema: openapi.String},
			{Name: "region", In: "query", Required: true, Schema: openapi.String},
			{Name: "snapshot", In: "query", Description: "Snapshot identifier provided in the response. Required when offset is greater than zero.", Schema: openapi.String},
			{Name: "offset", In: "query", Description: "Zero-based row offset", Schema: openapi.Integer},
			{Name: "limit", In: "query", Description: "1 to 100 items per page, default 50", Schema: openapi.Integer},
		},
		Responses: map[string]openapi.Response{
			"200": {Description: label + " page, snapshot ID, and observed time", Content: map[string]openapi.MediaType{
				"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"data": page}}},
			}},
			"400": {Description: "invalid query parameters"}, "401": {Description: "invalid service credentials"},
			"403": {Description: "project not accessible"}, "404": {Description: "parent cluster or complete snapshot not visible"},
			"409": {Description: "snapshot has been replaced; re-read from the first page"},
			"503": {Description: "asset storage unavailable"},
		},
	}
}
