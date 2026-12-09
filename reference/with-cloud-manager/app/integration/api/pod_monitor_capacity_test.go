package apitest

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/podmonitor"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

const capacityScope = "/v1/tenants/capacity/projects/project/pod-monitor/clusters/cluster-%d/namespaces/app"
const capacityToken = "pod-monitor-capacity-fixture-credential"

func TestAcceptancePodMonitorCapacity(t *testing.T) {
	if os.Getenv("CLOUD_MANAGER_POD_CAPACITY") != "1" {
		t.Skip("set CLOUD_MANAGER_POD_CAPACITY=1 to run the Pod monitor capacity gate")
	}
	db := dbtest.Open(t)
	db.SetMaxOpenConns(32)
	db.SetMaxIdleConns(32)
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	seedPodMonitorCapacity(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(api)
	defer server.Close()
	transport := &http.Transport{MaxIdleConns: 900, MaxIdleConnsPerHost: 900}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 6 * time.Second}
	type scenario struct {
		path   string
		target time.Duration
		valid  func(json.RawMessage) bool
	}
	series := scenario{"/series?window=15m", 2 * time.Second, func(data json.RawMessage) bool {
		var result podmonitor.Series
		return json.Unmarshal(data, &result) == nil && len(result.Points) >= 14 && len(result.Points) <= 15 && result.Points[0].Measured == 2000
	}}
	plans := []scenario{
		{"/pods", 300 * time.Millisecond, func(data json.RawMessage) bool {
			var result podmonitor.Page
			return json.Unmarshal(data, &result) == nil && len(result.Items) == 50 && result.Next != "" && result.Items[0].Usage != nil
		}},
		{"/overview", 300 * time.Millisecond, func(data json.RawMessage) bool {
			var result podmonitor.Overview
			return json.Unmarshal(data, &result) == nil && result.Total == 2000 && result.Ready == 1800 &&
				result.Unhealthy == 200 && result.Measured == 2000 && result.Usage != nil && result.Usage.CPU == 500000
		}},
		series,
	}
	read := func(cluster int, plan scenario) (time.Duration, error) {
		start := time.Now()
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+fmt.Sprintf(capacityScope, cluster)+plan.path, nil)
		if err != nil {
			return 0, err
		}
		request.Header.Set("Authorization", "Bearer "+capacityToken)
		response, err := client.Do(request)
		if err != nil {
			return 0, err
		}
		defer response.Body.Close()
		var envelope struct {
			Data json.RawMessage `json:"data"`
		}
		if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&envelope) != nil || !plan.valid(envelope.Data) {
			return 0, fmt.Errorf("cluster %d %s returned invalid data, status %d", cluster, plan.path, response.StatusCode)
		}
		return time.Since(start), nil
	}
	const clusters, browsers = 5, 300
	cold := make([]time.Duration, clusters)
	for i := range cold {
		duration, err := read(i+1, series)
		if err != nil {
			t.Fatal(err)
		}
		cold[i] = duration
	}
	assertPodLatency(t, "first query per cluster", cold, series.target)

	measurements := make([][]time.Duration, len(plans))
	for i := range measurements {
		measurements[i] = make([]time.Duration, browsers)
	}
	start := make(chan struct{})
	failures := make(chan error, browsers)
	var clients sync.WaitGroup
	for browser := range browsers {
		clients.Go(func() {
			<-start
			time.Sleep(time.Duration(browser%250) * time.Millisecond)
			for step := range plans {
				index := (browser + step) % len(plans)
				duration, err := read(browser%clusters+1, plans[index])
				if err != nil {
					failures <- err
					return
				}
				measurements[index][browser] = duration
			}
		})
	}
	close(start)
	clients.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	if t.Failed() {
		t.FailNow()
	}
	for i, plan := range plans {
		assertPodLatency(t, plan.path, measurements[i], plan.target)
	}
	assertPodCapacityPaging(t, client, server.URL, db)
}

func assertPodCapacityPaging(t *testing.T, client *http.Client, server string, db *sql.DB) {
	t.Helper()
	read := func(cluster int, query string, status int) podmonitor.Page {
		t.Helper()
		path := server + fmt.Sprintf(capacityScope, cluster) + "/pods?" + query
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer "+capacityToken)
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != status {
			t.Fatalf("paging returned status %d for %s, expected %d", response.StatusCode, path, status)
		}
		var envelope struct {
			Data podmonitor.Page `json:"data"`
		}
		if status == http.StatusOK {
			if err := json.NewDecoder(response.Body).Decode(&envelope); err != nil {
				t.Fatal(err)
			}
		}
		return envelope.Data
	}
	first := read(1, "sort=name&limit=1", 200)
	if len(first.Items) != 1 || first.Items[0].Name != "workload-1" || first.Next == "" {
		t.Fatalf("unexpected first sorted page: %+v", first)
	}
	cursor := "&after=" + url.QueryEscape(first.Next)
	second := read(1, "sort=name&limit=1"+cursor, 200)
	if len(second.Items) != 1 || second.Items[0].Name != "workload-10" {
		t.Fatalf("unexpected second sorted page: %+v", second)
	}
	read(2, "sort=name&limit=1"+cursor, 400)
	read(1, "sort=state&limit=1"+cursor, 400)
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_pod_monitor_scopes SET published=2,generation=2 WHERE cluster_id='cluster-1'`); err != nil {
		t.Fatal(err)
	}
	read(1, "sort=name&limit=1"+cursor, 409)
}

func assertPodLatency(t *testing.T, path string, measurements []time.Duration, target time.Duration) {
	t.Helper()
	slices.Sort(measurements)
	p95 := measurements[(len(measurements)*95+99)/100-1]
	t.Logf("%s requests=%d p95=%v target=%v", path, len(measurements), p95.Round(time.Millisecond), target)
	if p95 > target {
		t.Errorf("%s p95 %v exceeds %v", path, p95, target)
	}
}

func seedPodMonitorCapacity(t *testing.T, db *sql.DB) {
	t.Helper()
	statement := `
		INSERT INTO cmp_tenants VALUES ('capacity');
		INSERT INTO cmp_projects VALUES ('capacity','project');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
			VALUES ('capacity','reader','service','capacity','reader');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role)
			VALUES ('capacity','project','reader','viewer');
		INSERT INTO cmp_project_service_accounts (tenant_id,project_id,principal_id)
			VALUES ('capacity','project','reader');
		INSERT INTO cmp_local_connectors (tenant_id,project_id,connector_id,agent_id)
			VALUES ('capacity','project','agent','reader');
		INSERT INTO cmp_pod_monitor_scopes (tenant_id,project_id,cluster_id,namespace,site,connector_id,generation,published,observed_at,metrics_at)
			SELECT 'capacity','project','cluster-'||id,'app','lab','agent',1,1,statement_timestamp(),statement_timestamp()
			FROM generate_series(1,5) id;
		INSERT INTO cmp_pod_monitor_pods (tenant_id,project_id,cluster_id,namespace,generation,uid,name,node,state,document)
			SELECT tenant_id,project_id,cluster_id,namespace,1,'uid-'||n,'workload-'||n,'node-'||(n%20),
				CASE WHEN n%10=0 THEN 'unhealthy' ELSE 'ready' END,
				jsonb_build_object('uid','uid-'||n,'name','workload-'||n,'phase','Running','ready',n%10<>0,
					'deleting',false,'created_at',observed_at-interval '1 hour','containers',
					jsonb_build_array(jsonb_build_object('name','app','ready',n%10<>0,'restarts',0,'state','running')))
			FROM cmp_pod_monitor_scopes CROSS JOIN generate_series(1,2000) n;
		INSERT INTO cmp_pod_monitor_usage
			(tenant_id,project_id,cluster_id,namespace,report_at,pod_uid,container,sampled_at,window_ms,cpu_milli,memory_bytes)
			SELECT s.tenant_id,s.project_id,s.cluster_id,s.namespace,s.metrics_at,p.uid,'app',s.metrics_at,10000,250,33554432
			FROM cmp_pod_monitor_scopes s JOIN cmp_pod_monitor_pods p USING(tenant_id,project_id,cluster_id,namespace);
		INSERT INTO cmp_pod_monitor_rollups (tenant_id,project_id,cluster_id,namespace,bucket,measured,cpu_milli,memory_bytes)
			SELECT tenant_id,project_id,cluster_id,namespace,date_trunc('minute',observed_at)-n*interval '1 minute',2000,500000,67108864000
			FROM cmp_pod_monitor_scopes CROSS JOIN generate_series(0,10079) n;
		UPDATE cmp_pod_monitor_scopes SET state_counts=ARRAY[2000,1800,200,0,0,0,0],
			usage_summary=jsonb_build_object('measured',2000,'usage',jsonb_build_object('sampled_at',metrics_at,
				'cpu_milli',500000,'memory_bytes',67108864000,'containers',2000)),usage_summary_until=metrics_at+interval '3 minutes';
		ANALYZE cmp_pod_monitor_scopes;
		ANALYZE cmp_pod_monitor_pods;
		ANALYZE cmp_pod_monitor_usage;
		ANALYZE cmp_pod_monitor_rollups`
	if _, err := db.ExecContext(t.Context(), statement); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(capacityToken))
	if _, err := db.ExecContext(t.Context(), `INSERT INTO cmp_service_tokens (token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'capacity','reader',statement_timestamp()+interval '1 hour')`, hash[:]); err != nil {
		t.Fatal(err)
	}
}
