//go:build linux || darwin

package apitest

import (
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestWebsiteCertificateHistory(t *testing.T) {
	db := dbtest.Open(t)
	actors := seedRecoveryLedgerActors(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, actors)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	const path = editConnector + "/website-certificates"
	const history = path + "/history"
	const endpoint = history + "?source=edge"
	for _, q := range []string{"", "?source=", "?source=edge&source=other", "?source=bad%2Fpath", "?source=edge&extra=1"} {
		send("GET", history+q, "viewer", "", 400, nil)
	}
	send("GET", endpoint, "", "", 401, nil)
	send("GET", strings.Replace(endpoint, "/projects/project/", "/projects/restricted/", 1), "viewer", "", 403, nil)
	now := time.Now().UTC().Truncate(time.Second).Add(-80 * time.Second)
	expires := now.Add(time.Hour)
	ok, failed := true, false
	site := delivery.GatewaySiteStatus{Domain: "one.example.test", TLS: "expires_soon", CertificateSHA256: strings.Repeat("a", 64), ExpiresAt: &expires, HTTPStatus: 200}
	other := site
	other.Domain = "two.example.test"
	report := localruntime.WebsiteCertificateReport{Source: "edge", Available: &ok, MinimumHours: 168, Gateway: "web", Version: "v1", Sites: []delivery.GatewaySiteStatus{site, other}}
	write := func(i int, r localruntime.WebsiteCertificateReport) {
		t.Helper()
		r.ObservedAt = now.Add(time.Duration(i) * time.Second)
		send("PUT", path, "agent", workspaceJSON(t, r), 200, nil)
	}
	read := func(url string) []localruntime.WebsiteCertificateReport {
		t.Helper()
		var entries []localruntime.WebsiteCertificateReport
		send("GET", url, "viewer", "", 200, &entries)
		return entries
	}
	write(0, report)
	report.Sites = []delivery.GatewaySiteStatus{other, site}
	write(1, report)
	write(2, localruntime.WebsiteCertificateReport{Source: "edge", Available: &failed, MinimumHours: 168})
	write(1, report)
	renewed := now.Add(30 * 24 * time.Hour)
	site.TLS, site.CertificateSHA256, site.ExpiresAt = "valid", strings.Repeat("b", 64), &renewed
	report.Sites = []delivery.GatewaySiteStatus{site}
	write(3, report)
	write(3, report)
	rows := read(endpoint)
	if len(rows) != 3 || !rows[0].ObservedAt.Equal(now.Add(3*time.Second)) || rows[0].Sites[0].CertificateSHA256 != site.CertificateSHA256 ||
		rows[1].Available == nil || *rows[1].Available || len(rows[1].Sites) != 0 || rows[1].Gateway != "" || !rows[2].ObservedAt.Equal(now) || len(rows[2].Sites) != 2 {
		t.Fatalf("证书变化历史不符 %+v", rows)
	}
	if len(read(history+"?source=other")) != 0 || len(read(strings.Replace(endpoint, "/site/", "/second/", 1))) != 0 {
		t.Fatal("历史跨来源或连接器泄露")
	}
	for i := 4; i <= 69; i++ {
		report.Sites[0].HTTPStatus = 200 + i%2 + 1
		write(i, report)
	}
	rows = read(endpoint)
	if len(rows) != 64 || !rows[63].ObservedAt.Equal(now.Add(6*time.Second)) || !rows[0].ObservedAt.Equal(now.Add(69*time.Second)) {
		t.Fatal("历史保留上限或顺序错误")
	}
	const timeline = diagnosticsRoute + "?source=certificate&certificate_source=edge"
	send("GET", timeline, "", "", 401, nil)
	send("GET", strings.Replace(timeline, "/projects/project/", "/projects/restricted/", 1), "viewer", "", 403, nil)
	var first, second localruntime.DiagnosticTimelinePage
	raw := send("GET", timeline, "viewer", "", 200, &first)
	if len(first.Items) != 50 || first.Next == "" || strings.Contains(raw, site.CertificateSHA256) {
		t.Fatal("证书分页或脱敏异常")
	}
	send("GET", timeline+"&after="+first.Next, "viewer", "", 200, &second)
	if len(second.Items) != 14 || second.Next != "" || !second.Items[0].At.Before(first.Items[49].At) || second.Items[13].Context != site.Domain {
		t.Fatal("证书续页异常")
	}
	send("GET", timeline+"2&after="+first.Next, "viewer", "", 400, nil)
	report.Gateway = "replaced"
	report.Sites[0].CertificateSHA256 = strings.Repeat("c", 64)
	write(70, report)
	report.Sites = []delivery.GatewaySiteStatus{}
	write(71, report)
	report.Sites = []delivery.GatewaySiteStatus{site}
	write(72, report)
	send("GET", timeline, "viewer", "", 200, &first)
	if len(first.Items) < 3 || first.Items[0].Code != "certificate_observed" || first.Items[1].Code != "certificate_empty" || first.Items[2].Code != "certificate_observed" {
		t.Fatal("网关或域名变化误报证书轮换")
	}
	diagnosticExec(t, db, `DELETE FROM cmp_local_website_certificates WHERE source='edge'`)
	if len(read(endpoint)) != 0 {
		t.Fatal("监控来源删除后仍保留证书历史")
	}
}
