package kvmapp

import (
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
)

func kvmVMHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	kvmLiveMigrationHints(hints, operation)
	submit := operation("submitKVMVM", "202", "Pending-review VM task pinning a reservation and boot volume", true)
	submit.Body = transport.ServiceCatalogBody([]string{"placement_id", "boot_volume", "image_id"}, false)
	submit.Body.Description = "Bind a pre-provisioned exclusive boot_volume or a registered image_id, exactly one of the two."
	review := operation("reviewKVMVM", "200", "The VM task after independent review", true)
	review.Params = []openapi.Param{{Name: "If-Match", In: "header", Required: true, Schema: openapi.String}}
	review.Responses["412"] = openapi.Response{Description: "The current VM task revision is required"}
	review.Body = transport.ServiceCatalogBody([]string{"decision"}, false)
	shutdown := operation("requestKVMVMShutdown", "202", "A persistently accepted ACPI shutdown request pending review", true)
	shutdown.Params = review.Params
	shutdown.Responses["412"] = review.Responses["412"]
	shutdown.Responses["409"] = openapi.Response{Description: "The VM state does not allow submitting a shutdown"}
	hints["POST "+kvmVMShutdownRoute] = shutdown
	start := operation("requestKVMVMStart", "202", "A persistently accepted request to start a stopped VM pending independent review", true)
	start.Params = review.Params
	start.Responses["412"] = review.Responses["412"]
	start.Responses["409"] = openapi.Response{Description: "The current VM or host state does not allow starting the existing domain"}
	hints["POST "+kvmVMStartRoute] = start
	restart := operation("requestKVMVMRestart", "202", "A durable graceful shutdown and restart request pending independent review", true)
	restart.Params = review.Params
	restart.Responses["412"] = review.Responses["412"]
	restart.Responses["409"] = openapi.Response{Description: "The VM state or host generation does not allow a restart"}
	hints["POST "+kvmVMRestartRoute] = restart
	retirement := operation("requestKVMVMRetirement", "202", "A persistently accepted retirement request pending review", true)
	retirement.Params = review.Params
	retirement.Responses["412"] = review.Responses["412"]
	retirement.Responses["409"] = openapi.Response{Description: "The VM is not yet in a confirmed shutdown state"}
	hints["POST "+kvmVMRetirementRoute] = retirement
	hints["POST "+kvmVMsRoute] = submit
	hints["GET "+kvmVMRoute] = operation("getKVMVM", "200", "The project VM's task state and observation", false)
	hints["GET "+kvmVMHistoryRoute] = kvmVMHistoryHint(operation)
	hints["POST "+kvmVMRoute+"/review"] = review
	fenced := operation("requestKVMFencedVMRecovery", "202", "Record an outstanding on-site observation for a VM on a fenced host", true)
	fenced.Params = review.Params
	fenced.Responses["412"] = openapi.Response{Description: "The current VM revision and fence generation are required"}
	fenced.Body = transport.ServiceCatalogBody([]string{"recovery_id", "host_uuid", "observed", "evidence_sha256", "second_evidence_sha256"}, false)
	fenced.Body.Content["application/json"].Schema.Properties["fence_generation"] = openapi.Integer
	fenced.Body.Description = "Submit the recovery ID, host UUID, fence generation, observation, and evidence digest. A missing observation requires a separate second evidence digest."
	hints["POST "+kvmFencedVMRecoveryRoute] = fenced
	hints["GET "+kvmFencedVMRecoveryRoute] = operation("getKVMFencedVMRecovery", "200", "The VM's latest recovery evidence and review result", false)
	fenceReview := operation("reviewKVMFencedVMRecovery", "200", "On approval, atomically commit the VM observation and recovery decision", true)
	fenceReview.Params = review.Params
	fenceReview.Responses["412"] = fenced.Responses["412"]
	fenceReview.Body = transport.ServiceCatalogBody([]string{"recovery_id", "decision"}, false)
	hints["POST "+kvmFencedVMRecoveryRoute+"/review"] = fenceReview
	migration := operation("requestKVMColdMigration", "202", "Cold migration request pinning the source VM revision, target reservation, and raw backup", true)
	migration.Params = review.Params
	migration.Responses["412"] = review.Responses["412"]
	migration.Responses["409"] = openapi.Response{Description: "The source domain lacks conditions, or the backup or target reservation does not meet cold migration requirements"}
	migration.Body = transport.ServiceCatalogBody([]string{"migration_id", "target_placement_id", "image_id", "evidence_sha256"}, false)
	migration.Body.Content["application/json"].Schema.Properties["source_fence_generation"] = openapi.Integer
	migration.Body.Content["application/json"].Schema.Properties["require_verified_backup"] = openapi.Schema{Type: "boolean"}
	migration.Body.Description = "Fault evacuation requires an independently confirmed source fence generation. When target_placement_id is omitted, the service automatically reserves matching capacity in another failure domain."
	hints["POST "+kvmColdMigrationRoute] = migration
	hints["GET "+kvmColdMigrationRoute] = operation("getKVMColdMigration", "200", "The VM's latest cold migration request and review result", false)
	hints["GET "+kvmColdMigrationReceiptRoute] = operation("getKVMColdMigrationReceipt", "200", "Read the request, review, and source-side cleanup receipt by migration ID", false)
	hints["GET "+kvmColdMigrationEligibilityRoute] = operation("getKVMColdMigrationEligibility", "200", "Read the VM's current source eligibility and confirmed fence generation", false)
	history := operation("listKVMColdMigrations", "200", "Page through the VM's cold migration and evacuation history, most recent request first", false)
	history.Params = []openapi.Param{{Name: "after", In: "query", Schema: openapi.String}, {Name: "limit", In: "query", Schema: openapi.Integer}}
	history.Responses["400"] = openapi.Response{Description: "Invalid pagination parameters"}
	hints["GET "+kvmColdMigrationsRoute] = history
	migrationReview := operation("reviewKVMColdMigration", "200", "Independent review. Switches the placement and accepts the target host job in the same transaction.", true)
	migrationReview.Params = review.Params
	migrationReview.Responses["412"] = openapi.Response{Description: "The original VM revision and target host generation are required"}
	migrationReview.Responses["409"] = migration.Responses["409"]
	migrationReview.Body = transport.ServiceCatalogBody([]string{"migration_id", "decision"}, false)
	hints["POST "+kvmColdMigrationRoute+"/review"] = migrationReview

	for _, item := range []struct{ method, path, id, description string }{
		{"POST", kvmVMPollRoute, "pollKVMVM", "The host agent claims one work description. An empty object means there is no work."},
		{"POST", kvmVMJobRoute + "/arm", "armKVMVM", "Register the next host write, allowed only once."},
		{"POST", kvmVMBackupRoute, "authorizeKVMVMBackup", "The bound agent verifies the same VM revision and the retained boot volume for a local cold backup."},
		{"POST", kvmVMImageStageRoute, "authorizeKVMImageStage", "Re-check the agent generation, current revision, and independent review when staging the image."},
		{"PUT", kvmVMJobRoute + "/observation", "observeKVMVM", "Report a read-only observation of the same persistent domain; a missing or mismatched domain keeps the reservation held."},
	} {
		op := operation(item.id, "200", item.description, true)
		op.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
		op.Responses["412"] = openapi.Response{Description: "The host generation or VM task revision has changed"}
		fields := map[string]openapi.Schema{"uuid": openapi.String, "generation": openapi.Integer}
		if item.path == kvmVMPollRoute {
			op.Params = []openapi.Param{{Name: "restart", In: "query", Description: "Pass 1 only when the agent supports the two-step restart workflow", Schema: openapi.Integer}}
		} else {
			fields["revision"] = openapi.Integer
		}
		if item.method == "PUT" {
			fields["observed"] = openapi.String
		}
		op.Body = &openapi.RequestBody{Required: true, Description: item.description,
			Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: fields}}}}
		hints[item.method+" "+item.path] = op
	}
}
