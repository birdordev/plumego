package commands

import (
	"context"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

const operationsUsage = `usage: cloud-manager operations COMMAND TENANT PROJECT [OPTIONS]
  list [--status STATUS] [--queue-issue anomaly|overdue_recovery] [--review pending]
  backlog [--account ACCOUNT] [--region REGION]
  rollout
  budget
  set-budget --if-match REVISION < limits.json
  latency --from TIME --until TIME [--account ACCOUNT] [--region REGION] [--action ACTION] [--operation-ids-sha256] [--operation-targets-sha256] [--worker-revision REVISION]
  verify-latency < acceptance.json
  measure-admission < workload.json
  reconcile-admission --workload FILE [--api-revision COMMIT] < admission.json
  check-release-plan --policy POLICY_FILE [--preflight-index FILE --artifacts DIRECTORY]
  instance-lifecycle-progress --policy POLICY_FILE --lifecycle NAME < progress.json
  node-maintenance-progress --policy POLICY_FILE --maintenance NAME --artifacts DIRECTORY < progress.json
  prepare-release-evidence --policy POLICY_FILE --artifacts DIRECTORY < selection.json
  verify-release --policy POLICY_FILE --artifacts DIRECTORY --signature SIGNATURE_FILE < evidence.json
  build-receipt-witness --policy POLICY_FILE --case NAME [--lifecycle-progress FILE] < observer-trace.json
  build-resize-evidence --policy POLICY_FILE --case NAME < observer-trace.json
  verify-live-migration --policy POLICY_FILE --artifacts DIRECTORY --signature SIGNATURE_FILE < evidence.json
  verify-host-fence-evidence SITE HOST --host-uuid UUID --fence-revision REV --rejoin-revision REV --artifacts DIRECTORY --isolation FILE --rejoin FILE [--api-revision COMMIT]
  verify-host-fence-release --policy POLICY_FILE --artifacts DIRECTORY --signature SIGNATURE_FILE < evidence.json
  verify-evacuation-release --policy POLICY_FILE --artifacts DIRECTORY --signature SIGNATURE_FILE < evidence.json
  prepare-shared-storage-release --policy POLICY_FILE --artifacts DIRECTORY --draft NAME < selection.json
  verify-shared-storage-release --policy POLICY_FILE --artifacts DIRECTORY --signature SIGNATURE_FILE < evidence.json
  get OPERATION
  get-receipt --idempotency-key KEY
  review-batch --idempotency-key KEY < review.json
  get-review-batch-receipt --idempotency-key KEY
  events OPERATION [--after SEQUENCE] [--after-fingerprint SHA256] [--limit LIMIT]
  watch OPERATION [--after SEQUENCE] [--after-fingerprint SHA256] [--timeout DURATION]
  preview-delete --account ACCOUNT --region REGION --asset-id ID
  submit --idempotency-key KEY --if-match REVISION < request.json
  create-instance --idempotency-key KEY < request.json
  create-snapshot --idempotency-key KEY --if-match REVISION < request.json
  create-image --idempotency-key KEY --if-match REVISION < request.json
  copy-image --idempotency-key KEY --if-match REVISION < request.json
  delete-network --idempotency-key KEY --if-match REVISION < request.json
  retire-instance --idempotency-key KEY --if-match REVISION < request.json
  preview-retire --account ACCOUNT --region REGION --asset-id ID
  create-volume --idempotency-key KEY < request.json
  preview-volume-release --account ACCOUNT --region REGION --asset-id ID
  release-volume --idempotency-key KEY --if-match REVISION < request.json
  resize-instance-options --account ACCOUNT --region REGION --asset-id ID
  refresh-instance-resize-options --account ACCOUNT --region REGION --asset-id ID
  enable-bucket-encryption --idempotency-key KEY --if-match REVISION < request.json
  enable-bucket-public-access-block --idempotency-key KEY --if-match REVISION < request.json
  set-bucket-versioning --idempotency-key KEY --if-match REVISION < request.json
  resize-instance --idempotency-key KEY --if-match REVISION < request.json
  correct-instance-power --idempotency-key KEY --if-match REVISION < request.json
  resize-volume --idempotency-key KEY --if-match REVISION < request.json
  rename-database-instance --idempotency-key KEY --if-match REVISION < request.json
  recover-database-instance --idempotency-key KEY --if-match REVISION < request.json
  register-deployment < deployment.json
  get-deployment DEPLOYMENT
  report-deployment DEPLOYMENT < receipt.json
  request-reclaim --idempotency-key KEY --if-match REVISION < request.json
  current-reclaim --account ACCOUNT --region SITE --system-id UUID
  get-reclaim RECLAIM
  verify-reclaim-evidence RECLAIM --system-id UUID --artifacts DIRECTORY --evidence FILE [--isolation FILE]
  verify-reclaim-release --policy POLICY_FILE --artifacts DIRECTORY --signature SIGNATURE_FILE < evidence.json
  review-reclaim RECLAIM < decision.json
  claim-reclaim RECLAIM < claim.json
  report-reclaim RECLAIM < receipt.json
  recover-reclaim RECLAIM < recovery.json
  review-reclaim-recovery RECLAIM < decision.json
  bare-metal-pxe --idempotency-key KEY --if-match REVISION < request.json
  bare-metal-power --idempotency-key KEY --if-match REVISION < request.json
  rename-cache-instance --idempotency-key KEY --if-match REVISION < request.json
  recover-cache-instance --idempotency-key KEY --if-match REVISION < request.json
  create-database-backup --idempotency-key KEY --if-match REVISION < request.json
  create-cache-backup --idempotency-key KEY --if-match REVISION < request.json
  rename-load-balancer --idempotency-key KEY --if-match REVISION < request.json
  set-load-balancer-tls-policy --idempotency-key KEY --if-match REVISION < request.json
  rename-load-balancer-listener --idempotency-key KEY --if-match REVISION < request.json
  rename-load-balancer-target-group --idempotency-key KEY --if-match REVISION < request.json
  set-load-balancer-backend-weight --idempotency-key KEY --if-match REVISION < request.json
  detach-load-balancer-backend --idempotency-key KEY --if-match REVISION < request.json
  create-dns-record --idempotency-key KEY --if-match REVISION < request.json
  delete-dns-record --idempotency-key KEY --if-match REVISION < request.json
  scale-workload --idempotency-key KEY --if-match REVISION < request.json
  restart-workload --idempotency-key KEY --if-match REVISION < request.json
  set-cronjob-suspension --idempotency-key KEY --if-match REVISION < request.json
  set-node-scheduling --idempotency-key KEY --if-match REVISION < request.json
  drain-node --idempotency-key KEY --if-match REVISION < request.json
  update-dns-record --idempotency-key KEY --if-match REVISION < request.json
  set-dns-record-status --idempotency-key KEY --if-match REVISION < request.json
  attach-load-balancer-backend --idempotency-key KEY --if-match REVISION < request.json
  delete-image --idempotency-key KEY --if-match REVISION < request.json
  delete-snapshot --idempotency-key KEY --if-match REVISION < request.json
  rollback-snapshot --idempotency-key KEY --if-match REVISION < request.json
  restore-snapshot --idempotency-key KEY --if-match REVISION < request.json
  create-network --idempotency-key KEY [--if-match REVISION] < request.json
  revoke-security-rule --idempotency-key KEY --if-match REVISION < request.json
  release-elastic-ip --idempotency-key KEY --if-match REVISION < request.json
  bind-elastic-ip --idempotency-key KEY --if-match REVISION < request.json
  unbind-elastic-ip --idempotency-key KEY --if-match REVISION < request.json
  preview-batch < request.json
  submit-batch --idempotency-key KEY < request.json
  get-batch BATCH
  get-batch-receipt --idempotency-key KEY
  approve OPERATION --decision approve|reject [--deployment-id ID]
  cancel OPERATION
  resolve OPERATION --decision succeeded|failed --evidence-ref REF [--provider-request-id ID]
  retry-observation OPERATION --evidence-ref REF [--provider-resource-id RECORD_ID] [--repair-queue]`

func RunOperationsClient(ctx context.Context, args []string, address, token string, input io.Reader, output io.Writer, transport http.RoundTripper) error {
	base, err := projecthttp.BaseURL(address)
	if err != nil {
		return err
	}
	if len(args) != 0 && args[0] == "verify-latency" {
		if len(args) != 3 || !models.ValidRequestSegment(args[1]) || !models.ValidRequestSegment(args[2]) {
			return errors.New(operationsUsage)
		}
		return runOperationLatencyGate(ctx, base, args[1], args[2], token, input, output, transport)
	}
	if len(args) != 0 && args[0] == "verify-release" {
		return runOperationReleaseGate(ctx, base, args[1:], token, input, output, transport)
	}
	if len(args) != 0 && args[0] == "prepare-release-evidence" {
		return runPrepareReleaseEvidence(ctx, base, args[1:], token, input, output, transport)
	}
	if len(args) != 0 && args[0] == "check-release-plan" {
		return runOperationReleasePlanCheck(ctx, base, args[1:], token, output, transport)
	}
	if len(args) != 0 && args[0] == "instance-lifecycle-progress" {
		return runInstanceLifecycleProgress(ctx, base, args[1:], token, input, output, transport)
	}
	if len(args) != 0 && args[0] == "node-maintenance-progress" {
		return runNodeMaintenanceProgress(ctx, base, args[1:], token, input, output, transport)
	}
	if len(args) != 0 && args[0] == "build-receipt-witness" {
		return runReceiptLossWitnessBuild(ctx, base, args[1:], token, input, output, transport)
	}
	if len(args) != 0 && args[0] == "build-resize-evidence" {
		return runInstanceResizeEvidenceBuild(ctx, base, args[1:], token, input, output, transport)
	}
	if len(args) != 0 && args[0] == "verify-live-migration" {
		return runLiveMigrationVerification(ctx, base, args[1:], token, input, output, transport)
	}
	if len(args) != 0 && args[0] == "verify-host-fence-evidence" {
		return runHostFenceEvidenceCheck(ctx, base, args[1:], token, output, transport)
	}
	if len(args) != 0 && args[0] == "verify-host-fence-release" {
		return runHostFenceReleaseCheck(ctx, base, args[1:], token, input, output, transport)
	}
	if len(args) != 0 && args[0] == "verify-evacuation-release" {
		return runEvacuationReleaseCheck(ctx, base, args[1:], token, input, output, transport)
	}
	if len(args) != 0 && args[0] == "prepare-shared-storage-release" {
		return runPrepareSharedStorageRelease(ctx, base, args[1:], token, input, output, transport)
	}
	if len(args) != 0 && args[0] == "verify-shared-storage-release" {
		return runSharedStorageReleaseCheck(ctx, base, args[1:], token, input, output, transport)
	}
	if len(args) != 0 && args[0] == "verify-reclaim-evidence" {
		return runReclaimEvidenceCheck(ctx, base, args[1:], token, output, transport)
	}
	if len(args) != 0 && args[0] == "verify-reclaim-release" {
		return runReclaimReleaseCheck(ctx, base, args[1:], token, input, output, transport)
	}
	if len(args) != 0 && args[0] == "measure-admission" {
		if len(args) != 3 || !models.ValidRequestSegment(args[1]) || !models.ValidRequestSegment(args[2]) {
			return errors.New(operationsUsage)
		}
		return runOperationAdmission(ctx, base, args[1], args[2], token, input, output, transport)
	}
	if len(args) != 0 && args[0] == "reconcile-admission" {
		return runAdmissionReconciliation(ctx, base, args[1:], token, input, output, transport)
	}
	if len(args) != 0 && args[0] == "watch" {
		return runOperationWatch(ctx, base, args, token, output, transport)
	}
	plan, err := PlanOperationRequest(base, args)
	if err != nil {
		return err
	}
	return projecthttp.Run(ctx, plan, token, input, output, transport)
}

func readOperationTarget(target *url.URL, args []string) (*url.URL, error) {
	usage := errors.New(operationsUsage)
	if args[0] == "list" {
		return operationListClientTarget(target, args[3:])
	}
	if len(args) < 4 || !models.ValidRequestSegment(args[3]) {
		return nil, usage
	}
	target = target.JoinPath(url.PathEscape(args[3]))
	switch {
	case args[0] == "get" && len(args) == 4:
		return target, nil
	case args[0] == "events":
		flags := flag.NewFlagSet("operations events", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		after := flags.Int64("after", 0, "")
		fingerprint := flags.String("after-fingerprint", "", "")
		limit := flags.Int("limit", 50, "")
		if flags.Parse(args[4:]) != nil || flags.NArg() != 0 || *after < 0 || *limit < 1 || *limit > 100 ||
			(*fingerprint != "" && (*after == 0 || !operations.ValidEventCursorFingerprint(*fingerprint))) {
			return nil, usage
		}
		target = target.JoinPath("events")
		query := url.Values{"after": {strconv.FormatInt(*after, 10)}, "limit": {strconv.Itoa(*limit)}}
		if *fingerprint != "" {
			query.Set("after_fingerprint", *fingerprint)
		}
		target.RawQuery = query.Encode()
		return target, nil
	}
	return nil, usage
}

func operationListClientTarget(target *url.URL, args []string) (*url.URL, error) {
	flags := flag.NewFlagSet("operations list", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	keys := []string{"account", "region", "kind", "action", "status", "cursor"}
	for _, key := range keys {
		flags.String(key, "", "")
	}
	queueIssue := flags.String("queue-issue", "", "")
	review := flags.String("review", "", "")
	limit := flags.Int("limit", operations.DefaultOperationPageSize, "")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *limit < 1 || *limit > 100 {
		return nil, errors.New(operationsUsage)
	}
	values := url.Values{"limit": {strconv.Itoa(*limit)}}
	switch *queueIssue {
	case "":
	case "anomaly", "overdue_recovery":
		values.Set("queue_issue", *queueIssue)
	default:
		return nil, errors.New(operationsUsage)
	}
	for _, key := range keys {
		if value := flags.Lookup(key).Value.String(); value != "" {
			values.Set(key, value)
		}
	}
	if *review != "" {
		if *review != operations.PendingReview || values.Has("status") || values.Has("queue_issue") {
			return nil, errors.New(operationsUsage)
		}
		values.Set("review", *review)
	}
	target.RawQuery = values.Encode()
	return target, nil
}
