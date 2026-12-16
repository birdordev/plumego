package apitest

import (
	"database/sql"
	"encoding/json"
	"maps"
	"net/url"
	"os"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
)

func hostMetricFixture(t *testing.T) *localruntime.HostDetails {
	t.Helper()
	zero, ops, latency, busy := int64(0), int64(27), int64(4750), int64(1234)
	details := &localruntime.HostDetails{
		Load:  &localruntime.HostLoad{OneMilli: 425, FiveMilli: 312, FifteenMilli: 280},
		Tasks: &localruntime.HostTasks{Runnable: 2, Total: 300},
		Pressure: map[string]localruntime.HostPressure{
			"cpu": {Some: &localruntime.HostPressureWindows{TenSecondBPS: 1734}},
			"io":  {Full: &localruntime.HostPressureWindows{}},
		},
		Swap: &localruntime.HostSwap{TotalBytes: 8192},
		Disks: map[string]*localruntime.HostDiskRate{"vda": {ReadBytesPerSecond: 4096, ReadOpsPerSecond: &ops,
			ReadLatencyUS: &latency, BusyBPS: &busy}, "old-agent": {ReadBytesPerSecond: 20}, "missing": nil},
		Interfaces:  map[string]*localruntime.HostInterfaceRate{"eth0": {ReceivePacketsPerSecond: &ops, ReceiveErrorsPerSecond: &zero}},
		Filesystems: map[string]*localruntime.HostFilesystem{"root": {UsedBytes: 4096, TotalBytes: 8192, TotalInodes: 16, UsedInodes: 2}},
	}
	if path := os.Getenv("CMP_LIVE_HOST_DETAILS_INPUT"); path != "" {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(body, details); err != nil {
			t.Fatal(err)
		}
	}
	if details.Services == nil {
		details.Services = make(map[string]string)
	}
	details.Services["site-worker.service"] = "failed"
	details.Services["clean-worker.service"] = "active"
	details.Services["legacy-worker.service"] = "active"
	details.ServiceRestarts = map[string]uint32{"site-worker.service": 2, "clean-worker.service": 0}
	if path := os.Getenv("CMP_LIVE_HOST_RESTARTS_INPUT"); path != "" {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var observed localruntime.HostDetails
		if err := json.Unmarshal(body, &observed); err != nil {
			t.Fatal(err)
		}
		maps.Copy(details.Services, observed.Services)
		maps.Copy(details.ServiceRestarts, observed.ServiceRestarts)
	}
	details.Disks["missing"] = nil
	details.Disks["old-agent"] = &localruntime.HostDiskRate{ReadBytesPerSecond: 20}
	return details
}

func assertHostMetricHistory(t *testing.T, connector string, details *localruntime.HostDetails, send func(string, string, string, string, int, any) string) {
	t.Helper()
	path := connector + "/host-metric-history?"
	fetch := func(metric, entity string) localruntime.HostMetricHistory {
		t.Helper()
		params := url.Values{"resource": {"linux-host:fixture"}, "window": {"1h"}, "metric": {metric}}
		if entity != "" {
			params.Set("entity", entity)
		}
		var history localruntime.HostMetricHistory
		send("GET", path+params.Encode(), "viewer", "", 200, &history)
		if history.Step != 60 || history.Metric != metric || history.Entity != entity {
			t.Fatalf("host history did not match requested series: %+v", history)
		}
		return history
	}
	numeric := func(metric, entity string, expected int64) {
		t.Helper()
		history := fetch(metric, entity)
		if len(history.Items) != 1 || history.Items[0].Value == nil || *history.Items[0].Value != expected ||
			history.Items[0].State != nil || history.Items[0].Samples != 1 || len(history.Items[0].StateCounts) != 0 {
			t.Fatalf("metric %s did not retain its recorded value: %+v", metric, history)
		}
	}
	numeric("load_1m", "", details.Load.OneMilli)
	numeric("tasks_runnable", "", details.Tasks.Runnable)
	numeric("tasks_total", "", details.Tasks.Total)
	numeric("pressure_some_10s", "cpu", details.Pressure["cpu"].Some.TenSecondBPS)
	numeric("pressure_full_300s", "io", details.Pressure["io"].Full.ThreeHundredSecondBPS)
	numeric("swap_used", "", details.Swap.UsedBytes)
	numeric("disk_read", "vda", details.Disks["vda"].ReadBytesPerSecond)
	disk := details.Disks["vda"]
	for _, sample := range []struct {
		metric string
		value  *int64
	}{{"disk_read_ops", disk.ReadOpsPerSecond}, {"disk_write_ops", disk.WriteOpsPerSecond},
		{"disk_read_latency", disk.ReadLatencyUS}, {"disk_write_latency", disk.WriteLatencyUS}, {"disk_busy", disk.BusyBPS}} {
		if sample.value != nil {
			numeric(sample.metric, "vda", *sample.value)
		}
	}
	numeric("filesystem_used_inodes", "root", details.Filesystems["root"].UsedInodes)
	if network := details.Interfaces["eth0"]; network != nil {
		numeric("network_transmit", "eth0", network.TransmitBytesPerSecond)
		for _, sample := range []struct {
			metric string
			value  *int64
		}{{"network_receive_packets", network.ReceivePacketsPerSecond}, {"network_transmit_packets", network.TransmitPacketsPerSecond},
			{"network_receive_errors", network.ReceiveErrorsPerSecond}, {"network_transmit_errors", network.TransmitErrorsPerSecond}} {
			if sample.value != nil {
				numeric(sample.metric, "eth0", *sample.value)
			}
		}
	}
	if missing := fetch("disk_read_ops", "old-agent"); len(missing.Items) != 0 {
		t.Fatalf("older agent samples were converted into a zero value: %+v", missing)
	}
	if missing := fetch("disk_read", "missing"); len(missing.Items) != 0 {
		t.Fatalf("absent disk was converted into a zero value: %+v", missing)
	}
	// A valid series with no observation is distinct from a series of zeroes.
	if missing := fetch("pressure_full_60s", "memory"); details.Pressure["memory"].Full == nil && len(missing.Items) != 0 {
		t.Fatalf("absent pressure was converted into a zero value: %+v", missing)
	}
	for service, expected := range details.Services {
		status := fetch("service_state", service)
		if len(status.Items) != 1 || status.Items[0].State == nil || *status.Items[0].State != expected ||
			status.Items[0].Value != nil || status.Items[0].Samples != 1 || !maps.Equal(status.Items[0].StateCounts, map[string]int{expected: 1}) {
			t.Fatalf("unexpected service history: %+v", status)
		}
		if expected == "failed" && status.Items[0].FailedSamples != 1 {
			t.Fatalf("failed service count missing: %+v", status.Items[0])
		}
	}
	for service, value := range details.ServiceRestarts {
		numeric("service_restarts", service, int64(value))
	}
	if missing := fetch("service_restarts", "legacy-worker.service"); len(missing.Items) != 0 {
		t.Fatalf("missing restart counts were converted to zero: %+v", missing)
	}
	const restartQuery = "resource=linux-host%3Afixture&window=1h&metric=service_restarts"
	send("GET", path+restartQuery, "viewer", "", 400, nil)
	send("GET", path+restartQuery+"&entity=worker", "viewer", "", 400, nil)
	send("GET", path+restartQuery+"&entity=site-worker.service", "outsider", "", 403, nil)
	const query = "resource=linux-host%3Afixture&window=1h&metric=load_1m"
	send("GET", path+query, "outsider", "", 403, nil)
	send("GET", path+query+"&entity=vda", "viewer", "", 400, nil)
	send("GET", path+query+"&extra=0", "viewer", "", 400, nil)
	const pressureQuery = "resource=linux-host%3Afixture&window=1h&metric=pressure_full_10s"
	send("GET", path+pressureQuery+"&entity=cpu", "viewer", "", 400, nil)
	send("GET", path+pressureQuery+"&entity=io", "outsider", "", 403, nil)
}

func assertHostServiceRollup(t *testing.T, db *sql.DB, connector string, send func(string, string, string, string, int, any) string) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), `INSERT INTO cmp_local_host_samples
		(tenant_id, project_id, connector_id, resource_id, minute, measured_at, cpu_milli, memory_bytes, details)
		SELECT 'tenant','project','mac','linux-host:fixture', sample.at,sample.at,0,0,
			jsonb_build_object('services', jsonb_build_object('site-worker.service', sample.state),
				'service_restarts', jsonb_build_object('site-worker.service', sample.restarts))
		FROM (SELECT date_bin(INTERVAL '30 minutes',statement_timestamp(),TIMESTAMPTZ '2000-01-01T00:00:00Z')
			- INTERVAL '2 hours' + n * INTERVAL '1 minute' AS at, state, restarts
			FROM (VALUES (0,'failed',7),(1,'unavailable',NULL),(2,NULL,NULL),(3,'unknown',NULL),(4,'active',0)) AS fixture(n,state,restarts)) AS sample`)
	if err != nil {
		t.Fatal(err)
	}
	for window, step := range map[string]int{"24h": 300, "7d": 1800} {
		var series localruntime.HostMetricHistory
		send("GET", connector+"/host-metric-history?resource=linux-host%3Afixture&metric=service_state&entity=site-worker.service&window="+window,
			"viewer", "", 200, &series)
		want := map[string]int{"failed": 1, "unavailable": 1, "unknown": 1, "active": 1}
		if series.Step != step || len(series.Items) != 2 || series.Items[0].Samples != 4 || series.Items[0].FailedSamples != 1 ||
			series.Items[0].State == nil || *series.Items[0].State != "active" || !maps.Equal(series.Items[0].StateCounts, want) {
			t.Fatalf("%s aggregation lost the recovered state or earlier failure: %+v", window, series)
		}
		series = localruntime.HostMetricHistory{}
		send("GET", connector+"/host-metric-history?resource=linux-host%3Afixture&metric=service_restarts&entity=site-worker.service&window="+window,
			"viewer", "", 200, &series)
		if series.Step != step || len(series.Items) != 2 || series.Items[0].Samples != 2 ||
			series.Items[0].Value == nil || *series.Items[0].Value != 7 || series.Items[0].State != nil {
			t.Fatalf("%s aggregation lost peak restart count across reset: %+v", window, series)
		}
		series = localruntime.HostMetricHistory{}
		send("GET", connector+"/host-metric-history?resource=linux-host%3Afixture&metric=pressure_full_300s&entity=io&window="+window,
			"viewer", "", 200, &series)
		if len(series.Items) != 1 || series.Items[0].Value == nil || series.Items[0].Samples != 1 {
			t.Fatalf("%s aggregation included legacy reports without pressure: %+v", window, series)
		}
	}
}

func assertAnchoredServiceRestartHistory(t *testing.T, db *sql.DB, connector string, send diagnosticSend) {
	t.Helper()
	var first time.Time
	err := db.QueryRowContext(t.Context(), `SELECT min(minute) FROM cmp_local_host_samples
		WHERE (tenant_id,project_id,connector_id,resource_id)=('tenant','project','mac','linux-host:fixture')`).Scan(&first)
	if err != nil {
		t.Fatal(err)
	}
	const query = "?resource=linux-host%3Afixture&metric=service_restarts&entity=site-worker.service&window=1h"
	path := connector + "/host-metric-history" + query
	until := url.QueryEscape(first.Add(4 * time.Minute).UTC().Format(time.RFC3339))
	var history localruntime.HostMetricHistory
	send("GET", path+"&until="+until, "viewer", "", 200, &history)
	if len(history.Items) != 1 || !history.Items[0].At.Equal(first) ||
		history.Items[0].Value == nil || *history.Items[0].Value != 7 || history.Items[0].Samples != 1 {
		t.Fatalf("anchored service history included samples outside its window: %+v", history)
	}
	send("GET", path+"&until="+until, "outsider", "", 403, nil)
	send("GET", path+"&until="+until+"&until="+until, "viewer", "", 400, nil)
	send("GET", path+"&until=2026-12-15T12:00:01Z", "viewer", "", 400, nil)
	send("GET", path+"&until=", "viewer", "", 400, nil)
	send("GET", connector+"/host-metric-history?resource=linux-host%3Afixture&window=1h&metric=load_1m&until="+until, "viewer", "", 400, nil)
	var expired localruntime.HostMetricHistory
	send("GET", path+"&until=2000-01-01T12:00:00Z", "viewer", "", 200, &expired)
	if len(expired.Items) != 0 {
		t.Fatalf("expired history unexpectedly returned live samples: %+v", expired)
	}
}
