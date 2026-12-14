package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/delivery"
)

const firewallScanRoute = connectorRoute + "/firewall-scan"
const firewallScanCorrelationRoute = "/v1/tenants/:tenant/projects/:project/firewall-scan-correlations"

func readFirewallScanCorrelations(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	subject := values.Get("subject")
	tag, hasPrefix := strings.CutPrefix(subject, "scan/")
	if err != nil || len(values) != 0 && (len(values) != 1 || len(values["subject"]) != 1 ||
		!hasPrefix || !firewallScanSourceTag.MatchString(tag)) {
		return nil, ErrInvalid
	}
	return store.firewallScanCorrelations(ctx, req.token, req.scope, subject)
}

func publishFirewallScan(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input FirewallScanObservation
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 2048}); err != nil {
		return nil, err
	}
	return store.recordFirewallScan(ctx, req.token, req.scope, req.id, input)
}

func firewallScanHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	correlations := operation("readFirewallScanCorrelations", "200",
		"Read bounded cross-site firewall observations for the same source without releasing source tags", false)
	correlations.Params = []openapi.Param{{Name: "subject", In: "query", Schema: openapi.String,
		Description: "Optional public subject from a cross-site firewall scan alert"}}
	hints["GET "+firewallScanCorrelationRoute] = correlations
	op := operation("publishFirewallScanObservation", "200", "Record a bounded, site-scoped firewall detection summary", true)
	op.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
	op.Body = &openapi.RequestBody{Required: true, Content: map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"scope": openapi.String, "from": {Type: "string", Format: "date-time"},
			"until": {Type: "string", Format: "date-time"}, "detected": {Type: "boolean"}, "incomplete": {Type: "boolean"},
			"source_tags": {Type: "array", Items: &openapi.Schema{Type: "string"}}}}},
	}}
	hints["PUT "+firewallScanRoute] = op
}

func (a agent) publishFirewallScan(ctx context.Context, profile string) error {
	report, err := delivery.ReadFirewallScan(ctx, profile)
	if err != nil {
		return err
	}
	token, err := a.token()
	if err != nil {
		return err
	}
	detected, incomplete := len(report.Signals) != 0, report.Truncated || report.Malformed != 0
	tags, tagErr := a.firewallScanTags(report)
	data, err := json.Marshal(FirewallScanObservation{SourceTags: tags, Scope: report.Scope, From: report.From, Until: report.Until,
		Detected: &detected, Incomplete: &incomplete})
	if err != nil {
		return err
	}
	return errors.Join(tagErr, projecthttp.Run(ctx, projecthttp.Request{Target: a.target.JoinPath("firewall-scan"), Method: http.MethodPut,
		Status: http.StatusOK, Body: data}, token, nil, io.Discard, a.transport))
}
