import { translate } from '../../shared/i18n/runtime'
import { SelectField } from '../../shared/components/SelectField'
import { localDateTime } from '../../shared/display/time'

const categories = [
  ['', translate('ui.all_events')], ['account', translate('ui.cloud_account')], ['project_access', translate('ui.project_members')], ['ownership', translate('ui.asset_attribution')], ['operation', translate('ui.operation_status')], ['operation_budget', translate('ui.project_operation_quota')],
  ['approval', translate('ui.approval')], ['resolution', translate('ui.manual_disposal')], ['observation', translate('ui.continue')], ['catalog', translate('ui.service_catalog')],
  ['alert', translate('ui.project_alerts')], ['billing_budget', translate('ui.cloud_budget')], ['billing_allocation', translate('ui.cost_allocation')], ['tag_policy', translate('ui.label_rules')], ['change_ticket', translate('ui.change_of_change_tickets')], ['console_access', translate('ui.native_console')],
] as const

export function AuditFilters({ values }: { values: URLSearchParams }) {
  return <>
    <SelectField label={translate('ui.event_type')} name="category" initialValue={values.get('category')} options={categories} />
    <label>{translate('ui.account')}<input name="account" defaultValue={values.get('account') ?? ''} maxLength={128} /></label>
    <label>{translate('ui.object_id')}<input name="subject_id" defaultValue={values.get('subject_id') ?? ''} maxLength={512} /></label>
    <label>{translate('ui.start_time')}<input name="from" type="datetime-local" step="any" defaultValue={localDateTime(values.get('from'))} /></label>
    <label>{translate('ui.deadline')}<input name="until" type="datetime-local" step="any" defaultValue={localDateTime(values.get('until'))} /></label>
  </>
}
