package routers

import "github.com/birdordev/plumego/x/openapi"

func loadBalancerTLSPolicyOpenAPI(op, submit openapi.Op) openapi.Op {
	op.Params = submit.Params
	op.Responses["412"] = openapi.Response{Description: "Current listener TLS policy, parent instance ownership revision and current configuration snapshot required"}
	op.Responses["429"] = submit.Responses["429"]
	op.Body = &openapi.RequestBody{Required: true,
		Description: "Supported on Alibaba Cloud ALB HTTPS and NLB TCPSSL, and dedicated Huawei Cloud ELB V3 HTTPS. Specify account, region, asset_id, listener_id, current_policy and policy. If-Match is the parent load balancer ownership revision.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "asset_id": openapi.String, "listener_id": openapi.String,
			"current_policy": openapi.String, "policy": openapi.String,
		}}}}}
	return op
}
