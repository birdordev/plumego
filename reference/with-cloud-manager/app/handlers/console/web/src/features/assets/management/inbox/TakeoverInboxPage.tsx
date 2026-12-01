import { CollectionFilters } from '../../../../shared/collection/CollectionFilters'
import { CollectionPage } from '../../../../shared/collection/CollectionPage'
import { useCollection } from '../../../../shared/collection/useCollection'
import { ConsoleTable } from '../../../../shared/components/ConsoleTable'
import { RowAction } from '../../../../shared/components/RowAction'
import { timestamp } from '../../../../shared/display/time'
import { translate } from '../../../../shared/i18n/runtime'
import { takeoverModes } from '../TakeoverActivity'
import { managementTakeoverCollection } from './collection'
import { showTakeover } from './detail'

export default function TakeoverInboxPage({ canReview }: { canReview: boolean }) {
  const page = useCollection(managementTakeoverCollection)
  const base = page?.scope?.base
  if (!page || !base) return null
  const columns = [translate('ui.resources'), translate('ui.resource_type'), translate('ui.cloud_account'), translate('ui.region'),
    translate('ui.applicant'), translate('ui.management_takeover_target'), translate('ui.expires_at'), translate('ui.details')]
  const rows = page.items.map((item) => ({ key: item.id, cells: [
    item.name || item.asset_id, item.kind, item.account, item.region, item.requester, takeoverModes[item.mode], timestamp(item.expires_at),
    <RowAction onClick={() => showTakeover(base, item, canReview)}>{translate('ui.view')}</RowAction>,
  ] }))
  const filters = <CollectionFilters values={page.filters} onApply={managementTakeoverCollection.applyFilters}>
    {(values) => <>
      <label>{translate('ui.cloud_account')}<input name="account" defaultValue={values.get('account') ?? ''} maxLength={256} /></label>
      <label>{translate('ui.region')}<input name="region" defaultValue={values.get('region') ?? ''} maxLength={256} /></label>
      <label>{translate('ui.resource_type')}<input name="kind" defaultValue={values.get('kind') ?? ''} maxLength={64} /></label>
    </>}
  </CollectionFilters>
  return <CollectionPage {...page} onLoadNext={managementTakeoverCollection.loadNext} filters={filters}
    tools={<button type="button" onClick={() => void managementTakeoverCollection.refresh()}>{translate('ui.reload')}</button>}>
    <ConsoleTable columns={columns} rows={rows} />
  </CollectionPage>
}
