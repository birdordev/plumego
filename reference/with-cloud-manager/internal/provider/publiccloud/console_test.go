package publiccloud

import (
	"net/url"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestConsoleTargetsUseOnlyConfiguredEndpoint(t *testing.T) {
	proxy := &url.URL{Scheme: "https", Host: "console.example:8443", Path: "/console/websockify/"}
	const token = "fixture-console+token/=="
	const signed = "wss://console.example:8443/console/websockify/?s=" + token
	const viewer = "https://console.example:8443/console/vnc_auto.html?token=fixture-console-token"
	for _, test := range []struct {
		name, raw, key, want string
		huawei, tencent      bool
	}{
		{name: "tencent-opaque-token", raw: signed + "&password=&isWindows=false", key: "s", want: token, tencent: true},
		{name: "alibaba-opaque-token", raw: signed, key: "s", want: token},
		{name: "huawei-extra-viewer-options", raw: viewer + "&lang=EN&tLength=70", key: "token", want: "fixture-console-token", huawei: true},
		{name: "untrusted-host", raw: "wss://other.example:8443/console/websockify/?s=" + token},
		{name: "wrong-port", raw: "wss://console.example/console/websockify/?s=" + token},
		{name: "wrong-path", raw: "wss://console.example:8443/other?s=" + token},
		{name: "non-tls", raw: "ws://console.example:8443/console/websockify/?s=" + token},
		{name: "userinfo", raw: "wss://secret@console.example:8443/console/websockify/?s=" + token},
		{name: "repeat-token", raw: signed + "&s=fixture-console-token"},
		{name: "unknown-parameter", raw: signed + "&redirect=external"},
		{name: "secret-password", raw: signed + "&password=must-not-leave-the-vendor", tencent: true},
		{name: "unexpected-gui-path", raw: "https://console.example:8443/other/vnc_auto.html?token=fixture-console-token", huawei: true},
		{name: "huawei-extra-destination", raw: viewer + "&path=//untrusted.example", huawei: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var target *url.URL
			var err error
			if test.huawei {
				target, err = huaweiConsoleTarget(proxy, test.raw)
			} else {
				target, err = signedConsoleTarget(proxy, url.QueryEscape(test.raw), test.tencent)
			}
			if test.want == "" {
				if target != nil || !provider.IsFailure(err, provider.InvalidResponse) {
					t.Fatal("unsafe console response was accepted")
				}
				return
			}
			if err != nil || target == nil || target.Scheme != proxy.Scheme || target.Host != proxy.Host ||
				target.Path != proxy.Path || len(target.Query()) != 1 || target.Query().Get(test.key) != test.want || proxy.RawQuery != "" {
				t.Fatal("console target did not preserve the approved endpoint and token")
			}
		})
	}
}
