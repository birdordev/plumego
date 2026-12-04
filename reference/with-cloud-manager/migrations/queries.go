package migrations

import _ "embed"

//go:embed sql/event_delivery_claim.sql
var eventDeliveryClaimSQL string

func EventDeliveryClaim() string { return eventDeliveryClaimSQL }

//go:embed sql/event_delivery_settle.sql
var eventDeliverySettleSQL string

func EventDeliverySettle() string { return eventDeliverySettleSQL }

//go:embed sql/bucket_protection.sql
var bucketProtectionSQL string

func BucketProtection() string { return bucketProtectionSQL }

//go:embed sql/bucket_protection_alerts.sql
var bucketProtectionAlertsSQL string

func BucketProtectionAlerts() string { return bucketProtectionAlertsSQL }

//go:embed sql/database_protection.sql
var databaseProtectionSQL string

func DatabaseProtection() string { return databaseProtectionSQL }

//go:embed sql/database_protection_posture.sql
var databaseProtectionPostureSQL string

func DatabaseProtectionPosture() string { return databaseProtectionPostureSQL }

//go:embed sql/database_protection_alerts.sql
var databaseProtectionAlertsSQL string

func DatabaseProtectionAlerts() string { return databaseProtectionAlertsSQL }

//go:embed sql/cache_protection.sql
var cacheProtectionSQL string

func CacheProtection() string { return cacheProtectionSQL }

//go:embed sql/cache_protection_posture.sql
var cacheProtectionPostureSQL string

func CacheProtectionPosture() string { return cacheProtectionPostureSQL }

//go:embed sql/cache_protection_alerts.sql
var cacheProtectionAlertsSQL string

func CacheProtectionAlerts() string { return cacheProtectionAlertsSQL }

//go:embed sql/evaluate.sql
var evaluateSQL string

func Evaluate() string { return evaluateSQL }

//go:embed sql/freshness.sql
var freshnessSQL string

func Freshness() string { return freshnessSQL }

//go:embed sql/instance_power_drift_alerts.sql
var instancePowerDriftAlertsSQL string

func InstancePowerDriftAlerts() string { return instancePowerDriftAlertsSQL }

//go:embed sql/bare_metal_health_alerts.sql
var bareMetalHealthAlertsSQL string

func BareMetalHealthAlerts() string { return bareMetalHealthAlertsSQL }

//go:embed sql/kubernetes_node_alerts.sql
var kubernetesNodeAlertsSQL string

func KubernetesNodeAlerts() string { return kubernetesNodeAlertsSQL }

//go:embed sql/kubernetes_workload_alerts.sql
var kubernetesWorkloadAlertsSQL string

func KubernetesWorkloadAlerts() string { return kubernetesWorkloadAlertsSQL }

//go:embed sql/kubernetes_job_failure_witnesses.sql
var kubernetesJobFailureWitnessesSQL string

func KubernetesJobFailureWitnesses() string { return kubernetesJobFailureWitnessesSQL }

//go:embed sql/kubernetes_job_failure_settlement.sql
var kubernetesJobFailureSettlementSQL string

func KubernetesJobFailureSettlement() string { return kubernetesJobFailureSettlementSQL }

//go:embed sql/idle_report.sql
var idleReportSQL string

func IdleReport() string { return idleReportSQL }

//go:embed sql/project_budget_alerts.sql
var projectBudgetAlertsSQL string

func ProjectBudgetAlerts() string { return projectBudgetAlertsSQL }

//go:embed sql/project_summary.sql
var projectSummarySQL string

func ProjectSummary() string { return projectSummarySQL }

//go:embed sql/project_allocation_summary.sql
var projectAllocationSummarySQL string

func ProjectAllocationSummary() string { return projectAllocationSummarySQL }

//go:embed sql/reconcile.sql
var reconcileSQL string

func Reconcile() string { return reconcileSQL }

//go:embed sql/reconcile_coverage.sql
var reconcileCoverageSQL string

func ReconcileCoverage() string { return reconcileCoverageSQL }

//go:embed sql/terminal_backfill_select.sql
var terminalBackfillSelectSQL string

func TerminalBackfillSelect() string { return terminalBackfillSelectSQL }

//go:embed sql/terminal_backfill_insert.sql
var terminalBackfillInsertSQL string

func TerminalBackfillInsert() string { return terminalBackfillInsertSQL }

//go:embed sql/tag_compliance.sql
var tagComplianceSQL string

func TagCompliance() string { return tagComplianceSQL }

//go:embed sql/tag_policy_alerts.sql
var tagPolicyAlertsSQL string

func TagPolicyAlerts() string { return tagPolicyAlertsSQL }

//go:embed sql/workload_watch_claim.sql
var workloadWatchClaimSQL string

const WorkloadWatchAccountLeaseLimit = 2

func WorkloadWatchClaim() string { return workloadWatchClaimSQL }
