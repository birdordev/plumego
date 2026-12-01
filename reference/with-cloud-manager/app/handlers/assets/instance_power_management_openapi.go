package assets

import "github.com/birdordev/plumego/x/openapi"

func InstancePowerManagementOpenAPI(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	for _, item := range []struct{ method, id, description string }{
		{"GET", "getInstancePowerManagement", "Read the instance management mode, write coverage, and revisions"},
		{"PUT", "setInstancePowerManagement", "Change the instance management mode and write coverage with project administrator authorization"},
	} {
		write := item.method == "PUT"
		op := operation(item.id, "200", item.description, write)
		op.Params = []openapi.Param{
			{Name: "account", In: "query", Required: true, Schema: openapi.String},
			{Name: "region", In: "query", Required: true, Schema: openapi.String},
		}
		response := op.Responses["200"]
		response.Content = map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object", Properties: map[string]openapi.Schema{"data": {
				Type:       "object",
				Properties: map[string]openapi.Schema{"mode": openapi.String, "coverage": openapi.String, "revision": openapi.String, "ownership_revision": openapi.String},
			}},
		}}}
		op.Responses["200"] = response
		op.Responses["400"] = openapi.Response{Description: "Invalid asset reference or management mode"}
		if write {
			op.Params = append(op.Params, openapi.Param{Name: "If-Match", In: "header", Required: true, Schema: openapi.String})
			op.Responses["409"] = openapi.Response{Description: "Unsettled operation, active console access, or independent takeover approval required"}
			op.Responses["412"] = openapi.Response{Description: "The mode or ownership revision changed"}
			op.Body = &openapi.RequestBody{Required: true, Description: "Use observe, platform, or external. Supply ownership_revision as a decimal string. Coverage is power or lifecycle. Omit coverage to retain its current value.",
				Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
					Type:       "object",
					Properties: map[string]openapi.Schema{"mode": openapi.String, "coverage": openapi.String, "ownership_revision": openapi.String},
				}}}}
		}
		hints[item.method+" "+InstancePowerManagementRoute] = op
	}
}

func VolumeManagementOpenAPI(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	assetManagementOpenAPI(hints, operation, VolumeManagementRoute, "Volume", "volume", "")
}

const networkManagementKinds = "network, subnet, security-group, elastic-ip, load-balancer, or dns-zone. dns-zone requires region=global."

func NetworkManagementOpenAPI(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	assetManagementOpenAPI(hints, operation, NetworkManagementRoute, "Network", "network resource", networkManagementKinds)
}

func AssetManagementOpenAPI(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	assetManagementOpenAPI(hints, operation, AssetManagementRoute, "Asset", "asset",
		"volume, snapshot, image, database-instance, cache-instance, object-bucket, kubernetes-cluster, "+networkManagementKinds+" object-bucket also requires region=global.")
}

func assetManagementOpenAPI(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op, route, name, resource, kinds string) {
	for _, item := range []struct{ method, verb, description string }{
		{"GET", "get", "Read the " + resource + " management mode and revisions"},
		{"PUT", "set", "Change the " + resource + " management mode with project administrator authorization"},
	} {
		write := item.method == "PUT"
		op := operation(item.verb+name+"Management", "200", item.description, write)
		op.Params = []openapi.Param{
			{Name: "account", In: "query", Required: true, Schema: openapi.String},
			{Name: "region", In: "query", Required: true, Schema: openapi.String},
		}
		if kinds != "" {
			op.Params = append(op.Params, openapi.Param{Name: "kind", In: "path", Required: true, Schema: openapi.String,
				Description: kinds})
		}
		response := op.Responses["200"]
		response.Content = map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object", Properties: map[string]openapi.Schema{"data": {
				Type: "object", Properties: map[string]openapi.Schema{
					"mode": openapi.String, "revision": openapi.String, "ownership_revision": openapi.String,
				},
			}},
		}}}
		op.Responses["200"] = response
		op.Responses["400"] = openapi.Response{Description: "Invalid " + resource + " reference or management mode"}
		if write {
			op.Params = append(op.Params, openapi.Param{Name: "If-Match", In: "header", Required: true, Schema: openapi.String})
			op.Responses["409"] = openapi.Response{Description: "An unsettled write involving the " + resource + " or independent takeover approval required"}
			op.Responses["412"] = openapi.Response{Description: "The mode or ownership revision changed"}
			op.Body = &openapi.RequestBody{Required: true, Description: "Use observe, platform, or external. Supply ownership_revision as a decimal string.",
				Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
					Type: "object", Properties: map[string]openapi.Schema{"mode": openapi.String, "ownership_revision": openapi.String},
				}}}}
		}
		hints[item.method+" "+route] = op
	}
}
