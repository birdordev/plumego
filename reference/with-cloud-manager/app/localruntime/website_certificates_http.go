package localruntime

import (
	"context"
	"net/http"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
)

const websiteCertificatesRoute = connectorRoute + "/website-certificates"

func listWebsiteCertificates(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return store.websiteCertificates(ctx, req.token, req.scope, req.id)
}

func publishWebsiteCertificates(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var report WebsiteCertificateReport
	if err := contract.DecodeUniqueJSONRequest(r, &report, contract.JSONRequestOptions{MaxBytes: 16 << 10}); err != nil {
		return nil, err
	}
	return store.recordWebsiteCertificates(ctx, req.token, req.scope, req.id, report)
}

func websiteCertificatesHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	read := operation("listWebsiteCertificates", "200", "Read the latest site certificate observations for a connector", false)
	read.Responses["404"] = openapi.Response{Description: "Connector not found in this project"}
	hints["GET "+websiteCertificatesRoute] = read

	history := operation("listWebsiteCertificateHistory", "200", "List the latest 64 certificate state changes for a monitoring source", false)
	history.Params = []openapi.Param{{Name: "source", In: "query", Required: true, Schema: openapi.String, Description: "Monitoring source name"}}
	history.Responses["400"] = openapi.Response{Description: "Invalid certificate source filter"}
	history.Responses["404"] = read.Responses["404"]
	hints["GET "+websiteCertificateHistoryRoute] = history

	write := operation("publishWebsiteCertificates", "200", "Record site certificate checks from the bound connector", true)
	write.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
	write.Body = transport.ServiceCatalogBody([]string{"source", "available", "observed_at", "minimum_hours"}, true)
	write.Responses["400"] = openapi.Response{Description: "Invalid certificate observation"}
	write.Responses["409"] = openapi.Response{Description: "Connector certificate source limit reached"}
	hints["PUT "+websiteCertificatesRoute] = write
}
