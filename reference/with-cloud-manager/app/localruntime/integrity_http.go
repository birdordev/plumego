package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/delivery"
)

const siteIntegrityRoute = connectorRoute + "/site-integrity"

type siteIntegritySource struct {
	Name    string `json:"name"`
	Profile string `json:"profile"`
}

func validSiteIntegritySources(sources []siteIntegritySource) bool {
	if len(sources) > maxIntegritySources {
		return false
	}
	seen := make(map[string]bool, len(sources))
	for _, source := range sources {
		if !firewallScopeName.MatchString(source.Name) || !cleanAbsolute(source.Profile) || seen[source.Name] {
			return false
		}
		seen[source.Name] = true
	}
	return true
}

func publishSiteIntegrity(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input integrityObservation
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 1024}); err != nil {
		return nil, err
	}
	return store.recordSiteIntegrity(ctx, req.token, req.scope, req.id, input)
}

func siteIntegrityHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	op := operation("publishSiteIntegrityObservation", "200", "Record a site integrity result without file details", true)
	op.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
	op.Body = &openapi.RequestBody{Required: true, Content: map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object",
			Properties: map[string]openapi.Schema{"name": openapi.String, "observed_at": {Type: "string", Format: "date-time"},
				"drifted": {Type: "boolean"}, "incomplete": {Type: "boolean"}}}},
	}}
	hints["PUT "+siteIntegrityRoute] = op
}

func (a agent) publishSiteIntegrity(ctx context.Context, source siteIntegritySource) error {
	observedAt := time.Now().UTC()
	differences, err := delivery.CheckSiteIntegrity(ctx, source.Profile)
	incomplete := err != nil && !errors.Is(err, delivery.ErrSiteIntegrityDrift)
	drifted := false
	for _, difference := range differences {
		if difference.State == "unverified" {
			incomplete = true
		} else {
			drifted = true
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	token, err := a.token()
	if err != nil {
		return err
	}
	data, err := json.Marshal(integrityObservation{Name: source.Name, ObservedAt: observedAt, Drifted: &drifted, Incomplete: &incomplete})
	if err != nil {
		return err
	}
	return projecthttp.Run(ctx, projecthttp.Request{Target: a.target.JoinPath("site-integrity"), Method: http.MethodPut,
		Status: http.StatusOK, Body: data}, token, nil, io.Discard, a.transport)
}
