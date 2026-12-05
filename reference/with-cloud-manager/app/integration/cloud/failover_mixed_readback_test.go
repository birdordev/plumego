package cloudtest

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

var errDropMixedAdmissionReceipt = errors.New("drop the committed operation response")

type mixedAdmissionReadbackRelay struct {
	api     rolloutAPI
	dropped chan operations.Operation
	posts   atomic.Int32
	gets    atomic.Int32
}

func startMixedAdmissionReadbackRelay(t *testing.T, api rolloutAPI, revision string) *mixedAdmissionReadbackRelay {
	t.Helper()
	upstream, err := url.Parse("http://" + api.address)
	if err != nil {
		t.Fatal(err)
	}
	relay := &mixedAdmissionReadbackRelay{dropped: make(chan operations.Operation, 1)}
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	proxy.Transport = transport
	t.Cleanup(transport.CloseIdleConnections)
	proxy.ModifyResponse = func(response *http.Response) error {
		request := response.Request
		if request.Method != http.MethodPost || request.URL.Path != rolloutOperations ||
			request.Header.Get("Idempotency-Key") != mixedFailoverApplyingKey {
			return nil
		}
		header := response.Header.Values(models.OperationReceiptAssuranceHeader)
		if response.StatusCode != http.StatusAccepted || len(header) != 1 || header[0] != models.OperationReceiptStandbyAssurance ||
			response.Header.Get(models.BuildRevisionHeader) != revision {
			t.Errorf("注入断连前须收到带备库核验的原始 202: HTTP %d %v", response.StatusCode, header)
			return errors.New("upstream receipt could not be verified")
		}
		var accepted struct{ Data operations.Operation }
		if err := json.NewDecoder(response.Body).Decode(&accepted); err != nil || accepted.Data.ID == "" || accepted.Data.CreatedAt.IsZero() {
			t.Errorf("注入断连前须读到真实已受理操作: %v", err)
			return errors.New("upstream response omitted the operation")
		}
		select {
		case relay.dropped <- accepted.Data:
		default:
			t.Error("目标操作提交被意外发送了多次")
			return errors.New("unexpected repeated admission")
		}
		return errDropMixedAdmissionReceipt
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		if !errors.Is(err, errDropMixedAdmissionReceipt) {
			http.Error(w, "fixture upstream unavailable", http.StatusBadGateway)
			return
		}
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			relay.gets.Add(1)
		} else if r.Method != http.MethodPost || r.URL.Path != rolloutOperations || relay.posts.Add(1) > 2 {
			t.Error("收集或回查过程中出现非预期写请求")
			http.Error(w, "unexpected write", http.StatusMethodNotAllowed)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	server.Config.SetKeepAlivesEnabled(false)
	server.Start()
	t.Cleanup(server.Close)
	relay.api = api
	relay.api.address = strings.TrimPrefix(server.URL, "http://")
	return relay
}

func (r *mixedAdmissionReadbackRelay) assertDropped(t *testing.T, client []byte, confirmed string, pending operations.AdmissionReceipt) {
	t.Helper()
	select {
	case accepted := <-r.dropped:
		if accepted.ID != pending.ID || !accepted.CreatedAt.Equal(pending.CreatedAt) {
			t.Fatalf("被截断的真实 202 与在途操作账本不一致: %s", accepted.ID)
		}
	default:
		t.Fatal("代理没有观测到被截断的 202")
	}
	var report struct {
		Interrupted  bool `json:"interrupted"`
		ThresholdMet bool `json:"threshold_met"`
		Samples      []struct {
			IDs     []string `json:"operation_ids"`
			State   string   `json:"state"`
			Standby bool     `json:"api_standby_receipt"`
		} `json:"samples"`
	}
	if err := json.Unmarshal(client, &report); err != nil || report.Interrupted || report.ThresholdMet || len(report.Samples) != 2 ||
		report.Samples[0].State != "accepted" || !report.Samples[0].Standby || len(report.Samples[0].IDs) != 1 ||
		report.Samples[0].IDs[0] != confirmed || report.Samples[1].State != "unknown" || report.Samples[1].Standby ||
		len(report.Samples[1].IDs) != 0 || r.posts.Load() != 2 {
		t.Fatalf("原始客户端报告须保留一笔确认和一笔未知结果: %v %s", err, client)
	}
}

func (r *mixedAdmissionReadbackRelay) reconcile(t *testing.T, binary, revision string, admissions mixedFailoverAdmissions,
	pending operations.AdmissionReceipt,
) []byte {
	t.Helper()
	workload := filepath.Join(t.TempDir(), "admission-workload.json")
	if err := os.WriteFile(workload, admissions.client.input, 0600); err != nil {
		t.Fatal(err)
	}
	reads := r.gets.Load()
	raw, err := runWorkerLossClient(t.Context(), binary, r.api, admissions.client.output,
		"operations", "reconcile-admission", "tenant", "project", "--workload", workload, "--api-revision", revision)
	var report struct {
		ExpectedRevision string `json:"expected_api_revision"`
		Unresolved       int    `json:"unresolved"`
		Findings         []struct {
			Index      int                    `json:"index"`
			Original   string                 `json:"original_state"`
			State      string                 `json:"state"`
			Operations []operations.Operation `json:"operations"`
		} `json:"findings"`
	}
	if decodeErr := json.Unmarshal(raw, &report); err != nil || decodeErr != nil || report.ExpectedRevision != revision ||
		report.Unresolved != 0 || len(report.Findings) != 1 || r.gets.Load()-reads != 2 || r.posts.Load() != 2 {
		t.Fatalf("提升后的回查须只发两次 GET 并确认原操作: %v %v %s", err, decodeErr, raw)
	}
	found := report.Findings[0]
	if found.Index != 2 || found.Original != "unknown" || found.State != "committed_visible" || len(found.Operations) != 1 ||
		found.Operations[0].ID != pending.ID || !found.Operations[0].CreatedAt.Equal(pending.CreatedAt) {
		t.Fatalf("回查未找回原受理身份和时间: %+v", found)
	}
	t.Log("lost admission recovered from the promoted primary with two GETs and no POST retry")
	return raw
}
