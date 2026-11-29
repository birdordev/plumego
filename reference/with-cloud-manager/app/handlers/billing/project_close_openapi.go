package billinghttp

import "github.com/birdordev/plumego/x/openapi"

func ProjectCloseOpenAPI(auth []openapi.SecurityRequirement) openapi.Op {
	control := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"currency": openapi.String, "billed_cost": openapi.String, "effective_cost": openapi.String,
	}}
	account := openapi.Schema{Type: "object",
		Properties: map[string]openapi.Schema{"account": openapi.String, "provider": openapi.String, "revision": openapi.String,
			"report_sha256": openapi.String, "pull_evidence": closePullEvidenceSchema(), "totals": {Type: "array", Items: &control}},
	}
	manifest := openapi.Schema{Type: "object",
		Properties: map[string]openapi.Schema{"version": openapi.Integer, "tenant": openapi.String, "project": openapi.String,
			"period": openapi.String, "source": openapi.String, "accounts": {Type: "array", Items: &account}},
	}
	return openapi.Op{
		OperationID: "verifyProjectBillingClose",
		Summary:     "Replay approved project billing archives in one read-only snapshot",
		Security:    auth,
		Body: &openapi.RequestBody{Required: true, Description: "Approved version 1 billing close manifest with original currency amounts and revision strings. Each pull_evidence requires observation_sha256 and at least one of completion_sha256 or archive_sha256. Both are verified if supplied.",
			Content: map[string]openapi.MediaType{"application/json": {Schema: manifest}}},
		Responses: map[string]openapi.Response{
			"200": {Description: "Project close evidence with passed=false for reconciliation differences",
				Content: map[string]openapi.MediaType{"application/json": {Schema: projectCloseEvidenceSchema()}}},
			"400": {Description: "invalid manifest or scope different from the route"},
			"401": {Description: "credentials missing, expired, or invalid"},
			"403": {Description: "current identity lacks project billing administration permission or valid browser CSRF proof"},
			"413": {Description: "manifest exceeds 1 MiB"},
			"415": {Description: "JSON request required"},
			"422": {Description: "too many eligible accounts or the archived reports exceed the online replay budget"},
			"429": {Description: "one close verification is already running on this API replica"},
			"503": {Description: "storage or verification time budget unavailable"},
		},
	}
}

func projectCloseEvidenceSchema() openapi.Schema {
	issues := openapi.Schema{Type: "array", Items: &openapi.String}
	currency := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"currency": openapi.String, "billed_cost": openapi.String, "effective_cost": openapi.String, "issues": issues,
	}}
	reference := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"revision": openapi.String, "sha256": openapi.String, "rows": openapi.Integer,
	}}
	account := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"account": openapi.String, "issue": openapi.String, "current_report": reference,
		"report": {Type: "object", Properties: map[string]openapi.Schema{
			"approved": {Type: "object"}, "report_sha256": openapi.String, "current": openapi.Boolean, "rows": openapi.Integer,
			"passed": openapi.Boolean, "issues": issues, "currencies": {Type: "array", Items: &currency},
			"verified_pull_evidence": closePullEvidenceSchema(),
		}},
	}}
	return openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"data": {Type: "object", Properties: map[string]openapi.Schema{
			"tenant": openapi.String, "project": openapi.String, "period": openapi.String, "source": openapi.String,
			"as_of": {Type: "string", Format: "date-time"}, "manifest_sha256": openapi.String,
			"eligible_accounts": openapi.Integer, "passed": openapi.Boolean, "accounts": {Type: "array", Items: &account},
		}},
	}}
}

func closePullEvidenceSchema() openapi.Schema {
	return openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"observation_sha256": openapi.String, "completion_sha256": openapi.String, "archive_sha256": openapi.String,
	}}
}
