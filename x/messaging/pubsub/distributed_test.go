package pubsub

import (
	"encoding/json"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/birdordev/plumego/contract"
)

func testClusterConfig(nodeID, listenAddr string) ClusterConfig {
	config := DefaultClusterConfig(nodeID, listenAddr)
	config.AllowInsecureAuth = true
	return config
}

func joinTestClusterPair(t testing.TB) (*DistributedPubSub, *DistributedPubSub) {
	t.Helper()
	var listeners [2]net.Listener
	for i := range listeners {
		ln, err := newListener("127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		listeners[i] = ln
	}
	var nodes [2]*DistributedPubSub
	for i, id := range []string{"node1", "node2"} {
		ln := listeners[i]
		cfg := testClusterConfig(id, ln.Addr().String())
		if i == 1 {
			cfg.Peers = []string{listeners[0].Addr().String()}
		}
		node, err := NewDistributed(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = node.Close() })
		if err := node.joinCluster(t.Context(), func() (net.Listener, error) { return ln, nil }); err != nil {
			t.Fatalf("%s join: %v", id, err)
		}
		nodes[i] = node
	}
	if err := nodes[0].sendHeartbeat(t.Context(), listeners[1].Addr().String()); err != nil {
		t.Fatal(err)
	}
	return nodes[0], nodes[1]
}

func TestDistributedPubSub_Basic(t *testing.T) {
	t.Parallel()
	first, second := joinTestClusterPair(t)
	for _, node := range []*DistributedPubSub{first, second} {
		if got := len(node.Nodes()); got != 2 {
			t.Errorf("nodes discovered = %d, want 2", got)
		}
	}
}

func TestDistributedPubSub_GlobalPublish(t *testing.T) {
	t.Parallel()
	dps1, dps2 := joinTestClusterPair(t)

	// Subscribe on node2
	sub, err := dps2.Subscribe(t.Context(), "test.global", SubOptions{BufferSize: 10})
	if err != nil {
		t.Fatalf("Failed to subscribe: %v", err)
	}
	defer sub.Cancel()

	// Publish from node1
	msg := Message{
		ID:   "global-msg",
		Data: "hello cluster",
	}

	if err := dps1.PublishGlobal("test.global", msg); err != nil {
		t.Fatalf("Failed to publish globally: %v", err)
	}

	// Wait and check if received on node2
	select {
	case received := <-sub.C():
		if received.ID != "global-msg" {
			t.Errorf("Expected message ID 'global-msg', got '%s'", received.ID)
		}

	case <-time.After(1 * time.Second):
		t.Error("Did not receive message on node2 within timeout")
	}

	// Check stats
	stats1 := dps1.ClusterStats()
	if stats1.HealthyNodes < 1 {
		t.Logf("Note: Cluster may still be forming (healthy nodes: %d)", stats1.HealthyNodes)
	}
}

func TestDistributedPubSub_Heartbeat(t *testing.T) {
	t.Parallel()
	config := testClusterConfig("test-node", "127.0.0.1:0")
	config.HeartbeatInterval = 100 * time.Millisecond
	config.HeartbeatTimeout = 300 * time.Millisecond

	dps, err := NewDistributed(config)
	if err != nil {
		t.Fatalf("Failed to create node: %v", err)
	}
	defer dps.Close()

	ctx := t.Context()
	if err := dps.JoinCluster(ctx); err != nil {
		t.Fatalf("Failed to join cluster: %v", err)
	}

	// Check self is healthy
	nodes := dps.Nodes()
	foundSelf := false
	for _, node := range nodes {
		if node.ID == "test-node" && node.Healthy {
			foundSelf = true
			break
		}
	}

	if !foundSelf {
		t.Error("Self node not found or unhealthy")
	}
}

func TestDistributedPubSub_NodeFailure(t *testing.T) {
	t.Parallel()
	first, second := joinTestClusterPair(t)
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	first.nodesMu.Lock()
	peer := first.nodes["node2"]
	if peer == nil || !peer.Healthy {
		first.nodesMu.Unlock()
		t.Fatal("expected a healthy peer before expiry")
	}
	peer.LastSeen = time.Now().Add(-2 * first.config.HeartbeatTimeout)
	first.nodesMu.Unlock()
	first.checkNodeHealth()
	nodes := first.Nodes()
	if len(nodes) != 2 {
		t.Fatalf("nodes after expiry = %d, want 2", len(nodes))
	}
	for _, node := range nodes {
		if node.Healthy != (node.ID == "node1") {
			t.Errorf("unexpected health for %s: %t", node.ID, node.Healthy)
		}
	}
}

func TestDistributedPubSub_LocalTopics(t *testing.T) {
	t.Parallel()
	config := testClusterConfig("test", "127.0.0.1:17041")

	dps, err := NewDistributed(config)
	if err != nil {
		t.Fatalf("Failed to create node: %v", err)
	}
	defer dps.Close()

	// Subscribe to topics
	sub1, _ := dps.Subscribe(t.Context(), "topic.a", SubOptions{BufferSize: 1})
	defer sub1.Cancel()

	sub2, _ := dps.Subscribe(t.Context(), "topic.b", SubOptions{BufferSize: 1})
	defer sub2.Cancel()

	sub3, _ := dps.Subscribe(t.Context(), "topic.a", SubOptions{BufferSize: 1}) // duplicate
	defer sub3.Cancel()

	topics := dps.getLocalTopics()

	if len(topics) != 2 {
		t.Errorf("Expected 2 unique topics, got %d: %v", len(topics), topics)
	}

	// Check topics are sorted
	if len(topics) == 2 && topics[0] > topics[1] {
		t.Error("Topics not sorted")
	}
}

func TestDistributedPubSub_ClusterStats(t *testing.T) {
	t.Parallel()
	config := testClusterConfig("stats-test", "127.0.0.1:17051")

	dps, err := NewDistributed(config)
	if err != nil {
		t.Fatalf("Failed to create node: %v", err)
	}
	defer dps.Close()

	ctx := t.Context()
	_ = dps.JoinCluster(ctx)

	stats := dps.ClusterStats()

	if stats.TotalNodes != 1 {
		t.Errorf("Expected 1 total node (self), got %d", stats.TotalNodes)
	}

	if stats.HealthyNodes != 1 {
		t.Errorf("Expected 1 healthy node (self), got %d", stats.HealthyNodes)
	}
}

func TestDistributedPubSub_ConcurrentPublish(t *testing.T) {
	t.Parallel()
	dps1, _ := joinTestClusterPair(t)
	// Concurrent publishers
	const numGoroutines = 5
	const messagesPerGoroutine = 10

	var publishers sync.WaitGroup
	for id := range numGoroutines {
		publishers.Go(func() {
			for j := 0; j < messagesPerGoroutine; j++ {
				msg := Message{
					Data: id*messagesPerGoroutine + j,
				}
				if err := dps1.PublishGlobal("concurrent.topic", msg); err != nil {
					t.Errorf("publish: %v", err)
					return
				}
			}
		})
	}
	publishers.Wait()

	if got := dps1.ClusterStats().ClusterForwards; got != numGoroutines*messagesPerGoroutine {
		t.Fatalf("forwarded %d messages, want %d", got, numGoroutines*messagesPerGoroutine)
	}
}

func TestDistributedPubSub_MultipleSubscribers(t *testing.T) {
	t.Parallel()
	first, second := joinTestClusterPair(t)
	var subs [3]Subscription
	for i := range subs {
		sub, err := second.Subscribe(t.Context(), "fanout.topic", SubOptions{BufferSize: 5})
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Cancel()
		subs[i] = sub
	}
	msg := Message{ID: "fanout-msg", Data: "test"}
	if err := first.PublishGlobal("fanout.topic", msg); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(3 * time.Second)
	for i, sub := range subs {
		select {
		case got, ok := <-sub.C():
			if !ok || got.ID != msg.ID {
				t.Fatalf("subscriber %d: received %q, open=%t", i, got.ID, ok)
			}
		case <-deadline:
			t.Fatalf("subscriber %d: missing message", i)
		}
	}
}

func TestDistributedPubSub_InvalidConfig(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		config ClusterConfig
	}{
		{
			name:   "empty node ID",
			config: ClusterConfig{NodeID: "", ListenAddr: "127.0.0.1:18000"},
		},
		{
			name:   "empty listen addr",
			config: ClusterConfig{NodeID: "node1", ListenAddr: ""},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewDistributed(tt.config)
			if err == nil {
				t.Error("Expected error for invalid config")
			}
		})
	}
}

func TestDistributedPubSub_HTTPHandlersUseCanonicalResponses(t *testing.T) {
	config := testClusterConfig("node-http", "127.0.0.1:18101")

	dps, err := NewDistributed(config)
	if err != nil {
		t.Fatalf("NewDistributed: %v", err)
	}
	defer dps.Close()

	healthReq := httptest.NewRequest(http.MethodGet, "/health", nil)
	healthRec := httptest.NewRecorder()
	dps.handleHealth(healthRec, healthReq)
	if healthRec.Code != http.StatusOK {
		t.Fatalf("health status = %d, want %d", healthRec.Code, http.StatusOK)
	}
	assertPubSubJSONContentType(t, healthRec)

	health := decodePubSubData[clusterHealthResponse](t, healthRec)
	if health.NodeID != "node-http" {
		t.Fatalf("node_id = %v, want %q", health.NodeID, "node-http")
	}

	heartbeatBody := `{"node_id":"peer-1","addr":"127.0.0.1:18102","topics":["orders"],"timestamp":"2026-04-12T00:00:00Z","version":"1.0"}`
	heartbeatReq := httptest.NewRequest(http.MethodPost, "/heartbeat", strings.NewReader(heartbeatBody))
	heartbeatRec := httptest.NewRecorder()
	dps.handleHeartbeat(heartbeatRec, heartbeatReq)
	if heartbeatRec.Code != http.StatusOK {
		t.Fatalf("heartbeat status = %d, want %d", heartbeatRec.Code, http.StatusOK)
	}
	assertPubSubJSONContentType(t, heartbeatRec)

	heartbeatResp := decodePubSubData[heartbeatPayload](t, heartbeatRec)
	if heartbeatResp.NodeID != "node-http" {
		t.Fatalf("heartbeat node_id = %q, want %q", heartbeatResp.NodeID, "node-http")
	}

	syncReq := httptest.NewRequest(http.MethodGet, "/sync", nil)
	syncRec := httptest.NewRecorder()
	dps.handleSync(syncRec, syncReq)
	if syncRec.Code != http.StatusOK {
		t.Fatalf("sync status = %d, want %d", syncRec.Code, http.StatusOK)
	}
	assertPubSubJSONContentType(t, syncRec)

	syncResp := decodePubSubData[clusterSyncResponse](t, syncRec)
	if len(syncResp.Nodes) != 1 || syncResp.Nodes[0].ID != "peer-1" {
		t.Fatalf("unexpected sync nodes: %+v", syncResp.Nodes)
	}
}

func TestDistributedPubSub_EmptyTokenFailsClosed(t *testing.T) {
	config := DefaultClusterConfig("node-secure", "127.0.0.1:18112")

	dps, err := NewDistributed(config)
	if err != nil {
		t.Fatalf("NewDistributed: %v", err)
	}
	defer dps.Close()

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	dps.handleHealth(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("health status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	assertPubSubErrorCode(t, rec, contract.CodeUnauthorized)
}

func TestDistributedPubSub_AllowInsecureAuthOptIn(t *testing.T) {
	config := testClusterConfig("node-insecure", "127.0.0.1:18113")

	dps, err := NewDistributed(config)
	if err != nil {
		t.Fatalf("NewDistributed: %v", err)
	}
	defer dps.Close()

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	dps.handleHealth(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("health status = %d, want %d", rec.Code, http.StatusOK)
	}
}

func TestDistributedPubSub_HTTPHandlersReturnStructuredErrors(t *testing.T) {
	config := DefaultClusterConfig("node-http", "127.0.0.1:18111")
	config.AuthToken = "secret-token"

	dps, err := NewDistributed(config)
	if err != nil {
		t.Fatalf("NewDistributed: %v", err)
	}
	defer dps.Close()

	methodReq := httptest.NewRequest(http.MethodGet, "/heartbeat", nil)
	methodRec := httptest.NewRecorder()
	dps.handleHeartbeat(methodRec, methodReq)
	if methodRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("heartbeat method status = %d, want %d", methodRec.Code, http.StatusMethodNotAllowed)
	}
	assertPubSubErrorCode(t, methodRec, contract.CodeMethodNotAllowed)

	authReq := httptest.NewRequest(http.MethodGet, "/health", nil)
	authRec := httptest.NewRecorder()
	dps.handleHealth(authRec, authReq)
	if authRec.Code != http.StatusUnauthorized {
		t.Fatalf("health auth status = %d, want %d", authRec.Code, http.StatusUnauthorized)
	}
	assertPubSubErrorCode(t, authRec, contract.CodeUnauthorized)
}

func TestDistributedPubSub_ClusterPublishReturnsJSON(t *testing.T) {
	config := testClusterConfig("node-http", "127.0.0.1:18121")

	dps, err := NewDistributed(config)
	if err != nil {
		t.Fatalf("NewDistributed: %v", err)
	}
	defer dps.Close()

	body := `{"type":"publish","node_id":"peer-1","topic":"orders","message":{"data":"ok"},"timestamp":"2026-04-12T00:00:00Z"}`
	req := httptest.NewRequest(http.MethodPost, "/publish", strings.NewReader(body))
	rec := httptest.NewRecorder()
	dps.handleClusterPublish(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("publish status = %d, want %d", rec.Code, http.StatusOK)
	}
	assertPubSubJSONContentType(t, rec)

	resp := decodePubSubData[clusterPublishResponse](t, rec)
	if resp.Status != "ok" {
		t.Fatalf("publish status payload = %q, want %q", resp.Status, "ok")
	}
}

func TestDistributedPubSub_MalformedClusterJSONUsesInvalidJSONCode(t *testing.T) {
	config := testClusterConfig("node-http", "127.0.0.1:18123")

	dps, err := NewDistributed(config)
	if err != nil {
		t.Fatalf("NewDistributed: %v", err)
	}
	defer dps.Close()

	tests := []struct {
		name    string
		handler func(http.ResponseWriter, *http.Request)
		path    string
	}{
		{
			name:    "heartbeat",
			handler: dps.handleHeartbeat,
			path:    "/heartbeat",
		},
		{
			name:    "publish",
			handler: dps.handleClusterPublish,
			path:    "/publish",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tt.path, strings.NewReader("{"))
			rec := httptest.NewRecorder()
			tt.handler(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
			}
			assertPubSubErrorCode(t, rec, contract.CodeInvalidJSON)
		})
	}
}

func TestDistributedPubSub_ClusterPublishSanitizesLocalPublishError(t *testing.T) {
	config := testClusterConfig("node-http", "127.0.0.1:18122")

	dps, err := NewDistributed(config)
	if err != nil {
		t.Fatalf("NewDistributed: %v", err)
	}
	defer dps.Close()
	_ = dps.InProcBroker.Close()

	body := `{"type":"publish","node_id":"peer-1","topic":"orders","message":{"data":"ok"},"timestamp":"2026-04-12T00:00:00Z"}`
	req := httptest.NewRequest(http.MethodPost, "/publish", strings.NewReader(body))
	rec := httptest.NewRecorder()
	dps.handleClusterPublish(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("publish status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}

	errResp := decodePubSubError(t, rec)
	if errResp.Error.Message != "cluster publish failed" {
		t.Fatalf("error message = %q, want stable cluster publish failure", errResp.Error.Message)
	}
	if strings.Contains(errResp.Error.Message, "broker is closed") {
		t.Fatalf("error message leaked broker detail: %q", errResp.Error.Message)
	}
}

func assertPubSubJSONContentType(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if got := rec.Header().Get("Content-Type"); got != contract.ContentTypeJSON {
		t.Fatalf("content type = %q, want %q", got, contract.ContentTypeJSON)
	}
}

func assertPubSubErrorCode(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	resp := decodePubSubError(t, rec)
	if resp.Error.Code != want {
		t.Fatalf("error code = %q, want %q", resp.Error.Code, want)
	}
}

func decodePubSubData[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	assertPubSubJSONContentType(t, rec)

	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&env); err != nil {
		t.Fatalf("decode success envelope: %v", err)
	}
	if len(env.Data) == 0 {
		t.Fatal("success envelope missing data")
	}

	var body T
	if err := json.Unmarshal(env.Data, &body); err != nil {
		t.Fatalf("decode success data: %v", err)
	}
	return body
}

type pubSubErrorResponse struct {
	Error struct {
		Code     string                 `json:"code"`
		Message  string                 `json:"message"`
		Category contract.ErrorCategory `json:"category"`
		Type     contract.ErrorType     `json:"type,omitempty"`
		Details  map[string]any         `json:"details,omitempty"`
	} `json:"error"`
	RequestID string `json:"request_id,omitempty"`
}

func decodePubSubError(t *testing.T, rec *httptest.ResponseRecorder) pubSubErrorResponse {
	t.Helper()
	assertPubSubJSONContentType(t, rec)

	var resp pubSubErrorResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	return resp
}

func BenchmarkDistributedPubSub_LocalPublish(b *testing.B) {
	config := testClusterConfig("bench", "127.0.0.1:17081")

	dps, err := NewDistributed(config)
	if err != nil {
		b.Fatalf("Failed to create node: %v", err)
	}
	defer dps.Close()

	ctx := b.Context()
	_ = dps.JoinCluster(ctx)

	msg := Message{Data: []byte("benchmark message")}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = dps.Publish("bench.topic", msg)
	}
}

func BenchmarkDistributedPubSub_GlobalPublish(b *testing.B) {
	dps1, _ := joinTestClusterPair(b)
	msg := Message{Data: []byte("benchmark message")}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := dps1.PublishGlobal("bench.topic", msg); err != nil {
			b.Fatal(err)
		}
	}
}

func TestDistributedHeartbeatIntervalBounds(t *testing.T) {
	for _, d := range []time.Duration{-time.Second, time.Duration(math.MaxInt64/2) + 1} {
		broker, err := NewDistributed(ClusterConfig{NodeID: "node", ListenAddr: "127.0.0.1:0", HeartbeatInterval: d})
		if broker != nil {
			defer broker.Close()
		}
		if err == nil {
			t.Errorf("accepted interval %s", d)
		}
	}
}

func TestClusterNodesDetachTopics(t *testing.T) {
	broker, err := NewDistributed(ClusterConfig{NodeID: "local", ListenAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = broker.Close() })
	broker.nodes["peer"] = &ClusterNode{ID: "peer", Topics: []string{"updates"}}
	first := broker.Nodes()[0]
	first.ID = "changed"
	first.Topics[0] = "changed"
	second := broker.Nodes()[0]
	if second.ID != "peer" || second.Topics[0] != "updates" {
		t.Fatalf("node changed: %+v", second)
	}
}

func TestDistributedHeartbeatDefaultsAndStarts(t *testing.T) {
	for _, interval := range []time.Duration{0, time.Second} {
		cfg := testClusterConfig("local", "127.0.0.1:0")
		cfg.HeartbeatInterval = interval
		broker, err := NewDistributed(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = broker.Close() })
		want := interval
		if want == 0 {
			want = 5 * time.Second
		}
		if broker.config.HeartbeatInterval != want {
			t.Errorf("heartbeat interval = %v, want %v", broker.config.HeartbeatInterval, want)
		}
		if err := broker.JoinCluster(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := broker.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDistributedClusterLifecycleRejectsReuse(t *testing.T) {
	occupied, err := newListener("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = occupied.Close() })
	b, err := NewDistributed(testClusterConfig("node", occupied.Addr().String()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	if err := b.JoinCluster(t.Context()); err == nil {
		t.Fatal("join with occupied port succeeded")
	}
	if err := occupied.Close(); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- b.JoinCluster(t.Context()) }()
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatalf("join results = %v and %v", first, second)
	}
	if err := b.LeaveCluster(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := b.JoinCluster(t.Context()); err == nil {
		t.Error("rejoin succeeded")
	}
	rebound, err := newListener(b.config.ListenAddr)
	if err != nil {
		t.Fatalf("listener was not released: %v", err)
	}
	_ = rebound.Close()

	closed, err := NewDistributed(testClusterConfig("closed", "127.0.0.1:0"))
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	if err := closed.JoinCluster(t.Context()); err == nil {
		t.Error("closed instance joined")
	}
}
