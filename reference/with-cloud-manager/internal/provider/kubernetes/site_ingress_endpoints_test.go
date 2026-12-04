package kubernetes

import "testing"

func TestIngressUsesVerifiedTCPPortFromEndpointSlice(t *testing.T) {
	port := 8080
	for _, scenario := range []struct {
		name  string
		ports []siteEndpointPort
		want  endpointPortMatch
	}{
		{name: "具名端口", ports: []siteEndpointPort{{Name: "api", Port: &port}}, want: portVerified},
		{name: "其他端口", ports: []siteEndpointPort{{Name: "metrics", Port: &port}}, want: portUnrelated},
		{name: "UDP 端口", ports: []siteEndpointPort{{Name: "api", Protocol: "UDP", Port: &port}}, want: portUnrelated},
		{name: "缺少后端端口", ports: []siteEndpointPort{{Name: "api"}}, want: portUnverified},
		{name: "缺少端口声明", want: portUnverified},
		{name: "重复端口", ports: []siteEndpointPort{{Name: "api", Port: &port}, {Name: "api", Port: &port}}, want: portUnverified},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			if got := matchIngressEndpointPort(scenario.ports, "api"); got != scenario.want {
				t.Fatalf("端口归属判定不匹配: 得到 %d，希望 %d", got, scenario.want)
			}
		})
	}
}
