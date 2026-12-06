package routers

import "github.com/birdordev/plumego/x/openapi"

func loadBalancerTLSPolicyOpenAPI(op, submit openapi.Op) openapi.Op {
	op.Params = submit.Params
	op.Responses["412"] = openapi.Response{Description: "Current TLS policy or configuration binding, parent instance ownership revision and current configuration snapshot required"}
	op.Responses["429"] = submit.Responses["429"]
	op.Body = &openapi.RequestBody{Required: true,
		Description: "Specify account, region, asset_id, current_policy and policy. For Alibaba and Huawei include listener_id. For Tencent CLB omit listener_id, include tencent_tls, and use an empty current_policy to bind or an empty policy to unbind. If-Match is the parent load balancer ownership revision.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "asset_id": openapi.String, "listener_id": openapi.String,
			"current_policy": openapi.String, "policy": openapi.String,
			"tencent_tls": {Type: "object", Properties: map[string]openapi.Schema{"protocols": openapi.String, "ciphers": openapi.String}},
		}}}}}
	return op
}
