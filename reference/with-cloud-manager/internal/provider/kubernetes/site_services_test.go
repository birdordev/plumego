package kubernetes

import (
	"encoding/json"
	"testing"
)

func TestCountPublishedServiceAddresses(t *testing.T) {
	var document siteServiceDocument
	if err := json.Unmarshal([]byte(`{
		"spec":{"externalIPs":["192.0.2.12","192.0.2.12"]},
		"status":{"loadBalancer":{"ingress":[{"hostname":"Portal.Example.org."},{"hostname":"portal.example.org"},{"ip":"2001:db8::12"}]}}
	}`), &document); err != nil {
		t.Fatal(err)
	}
	counts, err := servicePublishedAddresses(document)
	if err != nil || counts.externalIPs != 1 || counts.ingress != 2 {
		t.Fatalf("公开地址计数不匹配: %+v %v", counts, err)
	}
}
