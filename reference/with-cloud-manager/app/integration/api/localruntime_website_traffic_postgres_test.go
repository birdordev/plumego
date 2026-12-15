package apitest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
)

func assertWebsiteTraffic(t *testing.T, connector string, send func(string, string, string, string, int, any) string) {
	t.Helper()
	root := connector + "/website-traffic"
	var list localruntime.WebsiteTrafficSites
	send("GET", root, "viewer", "", 200, &list)
	if len(list.Items) != 0 {
		t.Fatalf("unexpected traffic sources: %+v", list)
	}
	for _, format := range []string{"nginx", "caddy"} {
		batch := websiteTrafficFixture(t, format)
		path := root + "/" + format
		cursor := path + "/cursor"
		raw, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}
		var position localruntime.WebsiteTrafficCheckpoint
		send("GET", cursor, "viewer", "", 403, nil)
		send("GET", cursor, "agent", "", 200, &position)
		if position.Revision != 0 {
			t.Fatalf("unexpected initial cursor: %+v", position)
		}
		send("PUT", cursor, "viewer", string(raw), 403, nil)
		for range 2 {
			send("PUT", cursor, "agent", string(raw), 200, &position)
			if position.Revision != 1 || position.Cursor != batch.Cursor {
				t.Fatalf("wrong acknowledged cursor: %+v", position)
			}
		}
		batch.Cursor.Offset++
		conflict, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}
		send("PUT", cursor, "agent", string(conflict), 409, nil)
		batch.After++
		raw, err = json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}
		send("PUT", cursor, "agent", string(raw), 200, &position)

		var history localruntime.WebsiteTrafficHistory
		send("GET", path+"?window=1h", "outsider", "", 403, nil)
		send("GET", path+"?window=1h&window=7d", "viewer", "", 400, nil)
		send("GET", path+"?window=1h", "viewer", "", 200, &history)
		if history.Total.Requests != 4 || history.Total.PageViews != 2 || history.Total.ServerErrors != 2 ||
			history.Total.BytesOut == 0 || history.Latency.P95MS == 0 || history.Latency.P95Overflow ||
			len(history.Routes) != 2 || len(history.Items) == 0 || history.Site.Format != format {
			t.Fatalf("unexpected stored history: %+v", history)
		}
	}
	send("GET", root, "viewer", "", 200, &list)
	if len(list.Items) != 2 {
		t.Fatalf("expected two scoped traffic sources: %+v", list)
	}
}

func websiteTrafficFixture(t *testing.T, format string) localruntime.WebsiteTrafficBatch {
	t.Helper()
	if directory := os.Getenv("CMP_TEST_WEBSITE_TRAFFIC_LOG_DIR"); directory != "" {
		raw, err := os.ReadFile(filepath.Join(directory, format+".batch.json"))
		if err != nil {
			t.Fatal(err)
		}
		var batch localruntime.WebsiteTrafficBatch
		if err := json.Unmarshal(raw, &batch); err != nil {
			t.Fatal(err)
		}
		return batch
	}
	at := time.Now().UTC().Truncate(time.Minute)
	return localruntime.WebsiteTrafficBatch{
		Format: format,
		Cursor: localruntime.WebsiteTrafficCursor{File: strings.Repeat("1", 64), Offset: 1024, Anchor: strings.Repeat("2", 64)},
		Buckets: []localruntime.WebsiteTrafficBucket{
			{At: at, Route: "docs", WebsiteTrafficCounts: localruntime.WebsiteTrafficCounts{Requests: 1, BytesOut: 10, PageViews: 1}, Latency: [9]int64{1}},
			{At: at, Route: "errors", WebsiteTrafficCounts: localruntime.WebsiteTrafficCounts{Requests: 1, BytesOut: 10, ServerErrors: 1}, Latency: [9]int64{0, 1}},
		},
	}
}

func assertWebsiteTrafficWatch(t *testing.T, db *sql.DB, server *httptest.Server, token, connector string,
	send func(string, string, string, string, int, any) string,
) {
	t.Helper()
	directory := os.Getenv("CMP_TEST_WEBSITE_TRAFFIC_LOG_DIR")
	if directory == "" {
		return
	}
	dir := t.TempDir()
	tokenFile, config := filepath.Join(dir, "token"), filepath.Join(dir, "config.json")
	if err := os.WriteFile(tokenFile, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	routes := map[string]string{"/docs": "docs", "/broken": "errors"}
	configData := map[string]any{"token_file": tokenFile, "website_traffic": []map[string]any{
		{"name": "live-nginx", "format": "nginx", "path": filepath.Join(directory, "nginx.jsonl"), "routes": routes},
		{"name": "live-caddy", "format": "caddy", "path": filepath.Join(directory, "caddy.jsonl"), "routes": routes},
	}}
	data, err := json.Marshal(configData)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, data, 0o600); err != nil {
		t.Fatal(err)
	}
	runWebsiteTrafficWatch(t, db, server, config, false)
	runWebsiteTrafficWatch(t, db, server, config, true)
	for _, name := range []string{"live-nginx", "live-caddy"} {
		base := connector + "/website-traffic/" + name
		var history localruntime.WebsiteTrafficHistory
		send("GET", base+"?window=1h", "viewer", "", 200, &history)
		if history.Total.Requests != 2 || history.Total.ServerErrors != 1 || history.Total.PageViews != 1 {
			t.Fatalf("collector restart changed counts for %s: %+v", name, history)
		}
		var docs localruntime.WebsiteTrafficHistory
		send("GET", base+"?window=1h&route=docs", "viewer", "", 200, &docs)
		if docs.Route != "docs" || docs.Total.Requests != 1 || docs.Total.PageViews != 1 || docs.Total.ServerErrors != 0 || len(docs.Routes) != 2 {
			t.Fatalf("route selection mixed native traffic for %s: %+v", name, docs)
		}
	}
}

func runWebsiteTrafficWatch(t *testing.T, db *sql.DB, server *httptest.Server, config string, restarted bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- localruntime.Run(ctx, []string{"watch", "tenant", "project", "mac", config},
			server.URL, "", nil, io.Discard, server.Client().Transport)
	}()
	if restarted {
		// 等连接器重新读取已持久化的检查点，经过下一轮采集再检查总量。
		timer := time.NewTimer(2300 * time.Millisecond)
		defer timer.Stop()
		select {
		case err := <-result:
			t.Fatalf("collector stopped before restart verification: %v", err)
		case <-timer.C:
		}
	} else {
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for {
			var sites int
			if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_local_website_traffic_sources
				WHERE tenant_id='tenant' AND project_id='project' AND connector_id='mac'
				AND site_id IN ('live-nginx','live-caddy') AND revision=1`).Scan(&sites); err != nil {
				t.Fatal(err)
			}
			if sites == 2 {
				break
			}
			select {
			case err := <-result:
				t.Fatalf("collector stopped before publishing: %v", err)
			case <-ctx.Done():
				t.Fatal("collector failed to publish native logs before deadline")
			case <-ticker.C:
			}
		}
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("collector shutdown: %v", err)
	}
}
