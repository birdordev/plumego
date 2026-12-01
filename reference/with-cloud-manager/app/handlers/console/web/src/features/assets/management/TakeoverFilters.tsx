import { CollectionFilters } from '../../../shared/collection/CollectionFilters'
import { translate } from '../../../shared/i18n/runtime'
import { takeoverStatuses } from './TakeoverActivity'
import { takeoverHistoryStates } from './takeover-api'

export function TakeoverFilters({ filters, onApply, history = false }: {
  filters: string; onApply: (filters: string) => Promise<void>; history?: boolean
}) {
  return <CollectionFilters values={filters} onApply={onApply}>
    {(values) => <>
      <label>{translate('ui.cloud_account')}<input name="account" defaultValue={values.get('account') ?? ''} maxLength={256} /></label>
      <label>{translate('ui.region')}<input name="region" defaultValue={values.get('region') ?? ''} maxLength={256} /></label>
      <label>{translate('ui.resource_type')}<input name="kind" defaultValue={values.get('kind') ?? ''} maxLength={64} /></label>
      {history && <label>{translate('ui.status')}<select name="status" defaultValue={values.get('status') ?? ''}>
        <option value="">{translate('ui.management_takeover_all_history')}</option>
        {takeoverHistoryStates.options.map((status) => <option key={status} value={status}>{takeoverStatuses[status]}</option>)}
      </select></label>}
    </>}
  </CollectionFilters>
}
