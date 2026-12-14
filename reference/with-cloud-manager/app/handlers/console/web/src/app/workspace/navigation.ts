import { translate } from '@/shared/i18n/runtime'
import type { ConsoleIconName } from '@/shared/components/ConsoleIcon'
import type { View } from '../routes/registry'

export const navigationGroups = [
  { views: ['overview'] },
  { label: translate('ui.resources'), views: ['assets', 'cloud-accounts', 'kvm', 'local-runtime', 'container-operations', 'pod-monitor', 'container-monitor', 'service-catalog', 'console-grants'] },
  { label: translate('ui.operations'), views: ['operations', 'recovery-ledger', 'management-takeovers', 'management-takeover-history', 'batch', 'alerts', 'inventory-freshness', 'idle-instances'] },
  { label: translate('ui.governance'), views: ['power-drift', 'bucket-protection', 'database-protection', 'cache-protection', 'tag-compliance', 'ticket-policy', 'project-members', 'service-accounts', 'audit'] },
  { label: translate('ui.costs'), views: ['billing-summary', 'project-allocation', 'billing', 'billing-close', 'project-budget', 'billing-budget', 'billing-allocation', 'idle-resources'] },
] as const satisfies readonly { label?: string; views: readonly View[] }[]

export const viewPresentation = {
  overview: { icon: 'overview', intro: translate('ui.view_inventory_coverage_recent_operations_and_open_alerts_for_thi') },
  assets: { icon: 'assets', intro: translate('ui.finds_the_visible_cloud_resources_of_the_project_and_views_the_in') },
  'cloud-accounts': { icon: 'accounts', intro: translate('ui.manage_cloud_account_credential_references_project_sharing_and_in') },
  'pod-monitor': { icon: 'activity', intro: translate('pod.intro') },
  'container-monitor': { icon: 'activity', intro: translate('container_monitor.intro') },
  'container-operations': { icon: 'server', intro: translate('container_operations.intro') },
  'local-runtime': { icon: 'server', intro: translate('ui.local_connectors_intro') },
  kvm: { icon: 'server', intro: translate('ui.view_virtual_machines_host_houses_site_capacity_and_transport_ope') },
  'service-catalog': { icon: 'catalog', intro: translate('ui.request_resources_according_to_specifications_approved_by_the_pro') },
  'console-grants': { icon: 'terminal', intro: translate('ui.view_and_process_requests_for_native_console_and_serial_console_a') },
  operations: { icon: 'activity', intro: translate('ui.follow_up_on_resource_changes_approval_progress_and_implementatio') },
  'recovery-ledger': { icon: 'audit', intro: translate('recovery_ledger.intro') },
  'management-takeovers': { icon: 'shield', intro: translate('ui.management_takeover_inbox_intro') },
  'management-takeover-history': { icon: 'audit', intro: translate('ui.management_takeover_history_intro') },
  batch: { icon: 'batch', intro: translate('ui.preview_and_submit_multi_resource_operations_to_view_each_impleme') },
  alerts: { icon: 'bell', intro: translate('ui.access_to_project_alerts_and_corresponding_handling_status') },
  'inventory-freshness': { icon: 'time', intro: translate('ui.view_inventory_coverage_scheduling_backlog_and_the_last_completio') },
  'power-drift': { icon: 'activity', intro: translate('ui.project_instance_power_drift_intro') },
  'idle-instances': { icon: 'gauge', intro: translate('ui.check_for_recent_loads_and_sample_overlays_and_identify_inactive') },
  'idle-resources': { icon: 'gauge', intro: translate('ui.idle_resource_intro') },
  'tag-compliance': { icon: 'shield', intro: translate('ui.checks_by_resource_type_must_include_labels_and_observational_evi') },
  'bucket-protection': { icon: 'shield', intro: translate('ui.view_default_encryption_version_control_and_observation_coverage') },
  'cache-protection': { icon: 'shield', intro: translate('ui.cache_protection_hint') },
  'database-protection': { icon: 'shield', intro: translate('ui.check_for_backup_freshness_recovery_time_and_refreshing_failed') },
  'ticket-policy': { icon: 'ticket', intro: translate('ui.management_of_change_order_requirements_and_current_strategy_vers') },
  'project-members': { icon: 'accounts', intro: translate('ui.manage_roles_and_access_for_registered_identities_in_this_project') },
  'service-accounts': { icon: 'accounts', intro: translate('ui.register_automation_identities_and_manage_their_credentials_for_t') },
  audit: { icon: 'audit', intro: translate('ui.queries_about_delegation_of_authority_resource_changes_and_access') },
  billing: { icon: 'bill', intro: translate('ui.the_cost_of_searching_for_clouds_by_account_period_and_version') },
  'billing-summary': { icon: 'bill', intro: translate('ui.reconcile_project_costs_in_original_currency_and_billing_coverage') },
  'project-allocation': { icon: 'allocation', intro: translate('ui.project_allocation_intro') },
  'billing-close': { icon: 'bill', intro: translate('ui.billing_close_intro') },
  'billing-budget': { icon: 'budget', intro: translate('ui.view_budget_usage_and_cost_thresholds') },
  'project-budget': { icon: 'budget', intro: translate('ui.sets_a_total_amount_for_the_selected_cloud_account_to_see_the_res') },
  'billing-allocation': { icon: 'allocation', intro: translate('ui.maintenance_of_cost_sharing_rules_and_reading_of_consolidated_amo') },
} as const satisfies Record<View, { icon: ConsoleIconName; intro: string }>
