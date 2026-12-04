import { translate } from '../../../shared/i18n/runtime'
import { CollectionFilters } from '../../../shared/collection/CollectionFilters'
import { SelectField } from '../../../shared/components/SelectField'
import { providerOptions } from '../../../shared/display/providers'
import { siteFreshnessScope } from './api'
import { dispatchOptions } from './DispatchStatus'
import { freshnessStates } from './labels'

export function FreshnessFilters({ filters, apply }: { filters: string; apply: (filters: string) => void }) {
  return <CollectionFilters values={filters} onApply={apply}>{(values) => <>
    <SelectField label={translate('ui.inventory_report_scope')} name="scope" initialValue={values.get('scope')}
      options={[[ '', translate('ui.full_inventory_scope') ], [siteFreshnessScope, translate('ui.site_inventory_scope')]]} />
    <SelectField label={translate('ui.cloud_provider')} name="provider" initialValue={values.get('provider')} options={[[ '', translate('ui.all_manufacturers') ], ...providerOptions]} />
    <label>{translate('ui.account')}<input name="account" defaultValue={values.get('account') ?? ''} maxLength={128} /></label>
    <SelectField label={translate('ui.fresh_status')} name="state" initialValue={values.get('state')} options={[[ '', translate('ui.all_status') ], ...freshnessStates]} />
    <SelectField label={translate('ui.schedule_status')} name="dispatch_state" initialValue={values.get('dispatch_state')} options={[[ '', translate('ui.all_schedule_status') ], ...dispatchOptions]} />
    <SelectField label={translate('ui.sort_in_detail')} name="order" initialValue={values.get('order')} options={[[ '', translate('ui.planned_id') ], [ 'next_at', translate('ui.first_plan_priority') ]]} />
    <label>{translate('ui.freshness_window_seconds')}<input type="number" name="window_seconds" required min={60} max={604800}
      defaultValue={values.get('window_seconds') ?? 900} /></label>
  </>}</CollectionFilters>
}
