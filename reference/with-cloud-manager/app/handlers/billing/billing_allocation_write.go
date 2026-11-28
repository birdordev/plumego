package billinghttp

import (
	"net/http"
	"net/url"
	"strconv"

	"github.com/birdordev/plumego/x/openapi"

	billingservice "with-cloud-manager/app/services/billing"
	"with-cloud-manager/internal/billing"
)

const AllocationPreviewRoute = AllocationRoute + "/preview"

type allocationWriteTarget struct {
	key                        billing.Key
	revision                   int64
	reportDigest, policyDigest string
}

func AllocationWriteQuery(tenant, project, raw string, preview bool) (allocationWriteTarget, error) {
	if len(raw) > 1024 {
		return allocationWriteTarget{}, billing.ErrInvalid
	}
	params, err := url.ParseQuery(raw)
	if err != nil {
		return allocationWriteTarget{}, billing.ErrInvalid
	}
	var target allocationWriteTarget
	if !preview {
		report, policy := params["report_sha256"], params["policy_sha256"]
		if len(report) != 1 || len(policy) != 1 || len(report[0]) != 64 || len(policy[0]) != 64 {
			return allocationWriteTarget{}, billing.ErrInvalid
		}
		target.reportDigest, target.policyDigest = report[0], policy[0]
		params.Del("report_sha256")
		params.Del("policy_sha256")
	}
	target.key, target.revision, err = BillingQuery(tenant, project, params.Encode())
	if err != nil || target.revision == 0 {
		return allocationWriteTarget{}, billing.ErrInvalid
	}
	return target, nil
}

func allocationMatch(r *http.Request, preview bool) (int64, error) {
	headers := r.Header.Values("If-Match")
	if preview {
		if len(headers) == 0 {
			return 0, nil
		}
		return 0, billing.ErrInvalid
	}
	if len(headers) == 1 {
		if text, err := strconv.Unquote(headers[0]); err == nil && strconv.Quote(text) == headers[0] {
			if version, valid := billingservice.ParseRevision(text, true); valid {
				return version, nil
			}
		}
	}
	return 0, billing.ErrAllocationConflict
}

func AllocationWriteOpenAPI(auth []openapi.SecurityRequirement, preview bool) openapi.Op {
	op := AllocationOpenAPI(auth)
	op.Params = op.Params[:4]
	op.Params[3].Required = true
	op.Params[3].Description = "exact billing revision"
	op.Body = &openapi.RequestBody{Required: true, Description: "Cost allocation rules and default shares. Weights are in basis points.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object", Properties: map[string]openapi.Schema{
				"rules": {Type: "array", Items: &openapi.Schema{Type: "object"}},
				"default": {Type: "array", Items: &openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
					"center": openapi.String, "weight": openapi.Integer,
				}}},
			},
		}}},
	}
	op.Responses["413"] = openapi.Response{Description: "rules exceed the request body limit"}
	op.Responses["415"] = openapi.Response{Description: "JSON request required"}
	if preview {
		op.OperationID, op.Summary = "previewBillingAllocation", "Preview cost allocation for a specific billing revision"
		op.Responses["200"] = openapi.Response{Description: "Native-currency preview, billing digest, rule digest, and current allocation revision"}
		return op
	}
	op.OperationID, op.Summary = "publishBillingAllocation", "Publish the previewed native-currency cost allocation"
	op.Params = append(op.Params,
		openapi.Param{Name: "report_sha256", In: "query", Required: true, Schema: openapi.String, Description: "original billing digest returned by the preview"},
		openapi.Param{Name: "policy_sha256", In: "query", Required: true, Schema: openapi.String, Description: "rule digest returned by the preview"},
		openapi.Param{Name: "If-Match", In: "header", Required: true, Schema: openapi.String, Description: "current allocation revision; use quoted 0 for the first publish"})
	op.Responses["200"] = openapi.Response{Description: "Published revision or the original receipt for identical rules"}
	op.Responses["412"] = openapi.Response{Description: "billing digest, rule digest, or allocation revision changed"}
	return op
}
