import { translate } from '../../shared/i18n/runtime'
import { SelectField } from '../../shared/components/SelectField'

const states = [
  ['active', translate('ui.not_recovered')], ['open', translate('ui.pending_confirmation')], ['acknowledged', translate('ui.confirmed')], ['resolved', translate('ui.restored')], ['all', translate('ui.all')],
] as const

const rules = [
  ['', translate('ui.all_rules')], ['operation_review', translate('ui.operation_pending_review')], ['operation_delayed', translate('ui.operation_timed_out')],
  ['operation_queue_recovery', translate('ui.leases_to_take_over_backlog')], ['operation_queue_anomaly', translate('ui.operation_queue_anomaly')],
  ['scan_failures', translate('ui.repeated_inventory_failures')], ['scan_stale', translate('ui.inventory_data_is_stale')],
  ['bucket_encryption_unconfigured', translate('ui.object_drums_are_not_configured_for_default_encryption')], ['bucket_versioning_inactive', translate('ui.drum_version_control_not_enabled')],
  ['bucket_acl_public', translate('ui.bucket_acl_public')],
  ['bucket_public_access_block_incomplete', translate('ui.bucket_public_access_block_incomplete')],
  ['cache_backup_coverage', translate('ui.cache_protection_alert')],
  ['database_backup_coverage', translate('ui.insufficient_database_backup_security')], ['database_restore_coverage', translate('ui.database_restoration_window_is_not_secure_enough')],
  ['tag_noncompliant', translate('ui.missing_required_tags')],
  ['instance_power_drift', translate('ui.project_instance_power_drift')],
  ['bare_metal_health', translate('ui.bare_metal_health_alert')],
  ['bare_metal_storage_health', translate('ui.bare_metal_storage_health_alert')],
  ['kubernetes_node_not_ready', translate('ui.kubernetes_node_not_ready')],
  ['kubernetes_node_condition', translate('ui.kubernetes_node_condition')],
] as const

const billingRules = [
  ['billing_budget_warning', translate('ui.budget_early_warning')], ['billing_budget_exceeded', translate('ui.reached_budget_level')],
] as const

export function AlertFilters({ admin, values }: { admin: boolean; values: URLSearchParams }) {
  return <>
    <SelectField label={translate('ui.alert_status')} name="status" initialValue={values.get('status')} options={states} />
    <SelectField label={translate('ui.alert_rule')} name="rule" initialValue={values.get('rule')} options={admin ? [...rules, ...billingRules] : rules} />
  </>
}
