package cloudtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

type huaweiCacheClusterFixture struct {
	mode       string
	multiDB    bool
	badShape   atomic.Bool
	badConfig  atomic.Bool
	lateConfig atomic.Bool
	batchCalls atomic.Int32
	metricMode atomic.Int32
	changed    atomic.Bool
}

const (
	huaweiCacheMetricsNormal int32 = iota
	huaweiCacheMetricsMissing
	huaweiCacheMetricsDuplicate
	huaweiCacheMetricsChurn
)

func checkHuaweiCacheClusterPreflight(t *testing.T, f *huaweiCacheRecoveryFixture, submit func(string) operations.Operation,
	approve func(operations.Operation), wait func(operations.Operation, string) operations.Operation) {
	t.Helper()
	check := func(key string) {
		t.Helper()
		op := submit(key)
		approve(op)
		if wait(op, "failed").OutcomeReason != "provider_creation_blocked" || f.writes.Load() != 0 {
			t.Fatalf("invalid cluster evidence reached the migration API for %s", key)
		}
	}
	f.cluster.badShape.Store(true)
	check("mismatched-sharding")
	f.cluster.badShape.Store(false)
	f.hasData.Store(true)
	check("replica-has-data")
	f.hasData.Store(false)
	for _, fault := range []struct {
		name string
		mode int32
	}{{"missing-node-metric", huaweiCacheMetricsMissing}, {"duplicate-node-metric", huaweiCacheMetricsDuplicate}, {"changed-node", huaweiCacheMetricsChurn}} {
		f.cluster.metricMode.Store(fault.mode)
		check(fault.name)
	}
	f.cluster.changed.Store(false)
	f.cluster.metricMode.Store(huaweiCacheMetricsNormal)
	if f.cluster.mode == provider.HuaweiCacheProxy {
		f.cluster.badConfig.Store(true)
		check("invalid-multi-db")
		f.cluster.badConfig.Store(false)
		f.cluster.lateConfig.Store(true)
		check("backup-predates-proxy-config")
		f.cluster.lateConfig.Store(false)
	}
	if f.cluster.batchCalls.Load() < 4 {
		t.Fatal("the worker did not evaluate batched node evidence")
	}
}

func (f *huaweiCacheClusterFixture) nodes(zone string) any {
	rows := make([]map[string]any, 0, 5)
	for index := range 4 {
		dimensions := []map[string]string{{"name": "dcs_instance_id", "value": huaweiRestoreTargetID},
			{"name": "dcs_cluster_redis_node", "value": fmt.Sprintf("metric-%d", index)}}
		kind := "master"
		if index%2 == 1 {
			kind = "slave"
		}
		nodeID := fmt.Sprintf("node-%d", index)
		if f.changed.Load() && index == 3 {
			nodeID = "replacement-node"
		}
		rows = append(rows, map[string]any{"logical_node_id": fmt.Sprintf("logical-%d", index), "node_id": nodeID,
			"group_id": fmt.Sprintf("group-%d", index/2), "node_type": kind, "node_role": "redis-server", "status": "Active",
			"az_code": zone, "dimensions": dimensions})
	}
	if f.mode == provider.HuaweiCacheProxy {
		rows = append(rows, map[string]any{"logical_node_id": "logical-proxy", "node_id": "node-proxy", "node_type": "proxy",
			"node_role": "redis-proxy", "status": "Active", "az_code": zone})
	}
	return map[string]any{"instance_id": huaweiRestoreTargetID, "total": len(rows), "nodes": rows}
}

func (f *huaweiCacheClusterFixture) config(id string) any {
	value := "no"
	if f.multiDB {
		value = "yes"
	}
	if id == huaweiRestoreTargetID && f.badConfig.Load() {
		value = "mixed"
	}
	when := time.Now().UTC().Add(-2 * time.Hour)
	if id != huaweiRestoreTargetID && f.lateConfig.Load() {
		when = when.Add(90 * time.Minute)
	}
	return map[string]any{"instance_id": id, "config_time": when.Format(time.RFC3339), "config_status": "SUCCESS", "status": "RUNNING",
		"redis_config": []map[string]string{{"param_name": "multi-db", "param_value": value}}}
}

func (f *huaweiCacheClusterFixture) batchMetrics(t *testing.T, r *http.Request, nonempty bool) any {
	t.Helper()
	type dimension struct{ Name, Value string }
	var input struct {
		Metrics []struct {
			Namespace  string
			Metric     string `json:"metric_name"`
			Dimensions []dimension
		}
		From, To       int64
		Period, Filter string
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || len(input.Metrics) != 4 || input.To-input.From != 180000 || input.Period != "1" || input.Filter != "average" {
		t.Errorf("cluster metric request has an invalid shape: %v", err)
		return nil
	}
	f.batchCalls.Add(1)
	rows := make([]map[string]any, 0, 4)
	for index, row := range input.Metrics {
		metric := fmt.Sprintf("metric-%d", index)
		if row.Namespace != "SYS.DCS" || row.Metric != "keys" || len(row.Dimensions) != 2 ||
			row.Dimensions[0] != (dimension{"dcs_instance_id", huaweiRestoreTargetID}) || row.Dimensions[1] != (dimension{"dcs_cluster_redis_node", metric}) {
			t.Error("cluster metric did not bind a destination data node")
			return nil
		}
		var keyCount int
		if nonempty && index == 3 {
			keyCount = 1
		}
		rows = append(rows, map[string]any{"namespace": "SYS.DCS", "metric_name": "keys",
			"dimensions": []map[string]string{{"name": "dcs_cluster_redis_node", "value": metric}, {"name": "dcs_instance_id", "value": huaweiRestoreTargetID}},
			"datapoints": []map[string]any{{"timestamp": input.To - 100000, "average": 0}, {"timestamp": input.To - 40000, "average": keyCount}}})
	}
	switch f.metricMode.Load() {
	case huaweiCacheMetricsMissing:
		rows = rows[:3]
	case huaweiCacheMetricsDuplicate:
		rows[3] = rows[0]
	case huaweiCacheMetricsChurn:
		f.changed.Store(true)
	}
	return map[string]any{"metrics": rows}
}
