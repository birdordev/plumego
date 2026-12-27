package discovery_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/birdordev/plumego/x/gateway"
	"github.com/birdordev/plumego/x/gateway/discovery"
)

func ExampleNewStatic() {
	client := discovery.NewStatic(map[string][]string{
		"orders": {"http://orders.example:8080"},
	})
	defer client.Close()

	urls, err := client.Resolve(context.Background(), "orders")
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println("configured:", urls)

	proxy, err := gateway.NewGateway(gateway.GatewayConfig{
		ServiceName: "orders",
		Discovery:   client,
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	// Stop the asynchronous watch before closing the discovery client.
	defer proxy.Close()
	mux := http.NewServeMux()
	mux.Handle("/orders/", proxy)

	// Output:
	// configured: [http://orders.example:8080]
}

func ExampleNewConsul() {
	client, err := discovery.NewConsul("127.0.0.1:8500", discovery.ConsulConfig{
		Datacenter: "dc1",
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	defer client.Close()

	// Resolve or Watch contacts the agent. Construction alone is local.
	fmt.Println("client configured")
	// Output: client configured
}

func TestConsulConstructionDoesNotContactAgent(t *testing.T) {
	agent := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected request during client setup or shutdown")
	}))
	defer agent.Close()

	client, err := discovery.NewConsul(agent.Listener.Addr().String(), discovery.ConsulConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
}
