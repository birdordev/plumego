package kvmapp

import (
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
)

func kvmLiveMigrationHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	list := operation("listKVMLiveMigrations", "200", "Live migration records for a VM, most recent request first. Returns next when more records follow.", false)
	list.Params = []openapi.Param{
		{Name: "after", In: "query", Schema: openapi.String, Description: "The next returned by the previous page for the same VM."},
		{Name: "limit", In: "query", Schema: openapi.Integer, Description: "default 50, maximum 100."},
	}
	list.Responses["400"] = openapi.Response{Description: "Invalid pagination parameters"}
	hints["GET "+kvmLiveMigrationsRoute] = list
	targets := operation("listKVMLiveMigrationTargets", "200", "Admins view same-site candidates that meet configuration, capacity sampling, and placement group constraints. Approval re-checks live constraints and available capacity.", false)
	targets.Params = list.Params
	targets.Responses["400"] = list.Responses["400"]
	targets.Responses["409"] = openapi.Response{Description: "The source VM currently does not meet the live migration conditions"}
	hints["GET "+kvmLiveMigrationTargetsRoute] = targets
	request := operation("requestKVMLiveMigration", "202", "Register a running VM migration request within the same shared pool", true)
	request.Params = []openapi.Param{{Name: "If-Match", In: "header", Required: true, Schema: openapi.String}}
	request.Responses["412"] = openapi.Response{Description: "The current VM revision has changed"}
	request.Body = transport.ServiceCatalogBody([]string{"migration_id", "target_host"}, false)
	hints["POST "+kvmLiveMigrationsRoute] = request
	hints["GET "+kvmLiveMigrationRoute] = operation("getKVMLiveMigration", "200", "Read the migration status, control-plane handoff timestamps, and the source UUIDs verified during target preparation and completion when present", false)
	review := operation("reviewKVMLiveMigration", "200", "Independently approve and reserve target compute resources; may be rejected before dispatch", true)
	review.Params = request.Params
	review.Responses["412"] = request.Responses["412"]
	review.Responses["409"] = openapi.Response{Description: "The target cannot meet current capacity or placement group constraints, or the migration is no longer reviewable"}
	review.Body = transport.ServiceCatalogBody([]string{"decision"}, false)
	hints["POST "+kvmLiveMigrationRoute+"/review"] = review
	abort := operation("abortFencedKVMLiveMigration", "200", "Terminate a dispatched migration after independently confirming both ends are fenced and target cleanup", true)
	abort.Params = request.Params
	abort.Responses["412"] = openapi.Response{Description: "The current migration revision is required"}
	abort.Body = transport.ServiceCatalogBody([]string{"evidence_sha256"}, false)
	hints["POST "+kvmLiveMigrationRoute+"/abort"] = abort
	agent := operation("applyKVMLiveMigrationCommand", "200", "The bound source or target agent advances the same migration generation", true)
	agent.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
	agent.Responses["412"] = openapi.Response{Description: "The agent, host, VM, or migration revision has changed"}
	agent.Responses["409"] = openapi.Response{Description: "The source identity, stored preparation, or migration state does not permit this action"}
	agent.Body = transport.ServiceCatalogBody([]string{"uuid", "action", "network_sha256", "source_mac", "source_uuid"}, false)
	agent.Body.Description = "Source agents set verify_before_write=true on arm and must call verify with the armed revision, network digest and MAC immediately before invoking libvirt. Target agents submit source_uuid for prepare and complete after read-only TLS verification. Complete also requires the source domain to be absent."
	properties := agent.Body.Content["application/json"].Schema.Properties
	properties["generation"], properties["revision"] = openapi.Integer, openapi.Integer
	properties["verify_before_write"] = openapi.Boolean
	hints["POST "+kvmLiveMigrationAgentRoute] = agent
}
