import { CollectionPage } from '../../../../shared/collection/CollectionPage'
import { useCollection } from '../../../../shared/collection/useCollection'
import { ConsoleTable } from '../../../../shared/components/ConsoleTable'
import { RowAction } from '../../../../shared/components/RowAction'
import { timestamp } from '../../../../shared/display/time'
import { translate } from '../../../../shared/i18n/runtime'
import { takeoverStatuses } from '../TakeoverActivity'
import { TakeoverFilters } from '../TakeoverFilters'
import { managementTakeoverHistory } from './collection'
import { showTakeoverRecord } from './detail'

export default function TakeoverHistoryPage() {
  const page = useCollection(managementTakeoverHistory)
  const base = page?.scope?.base
  if (!page || !base) return null
  const columns = [translate('ui.resources'), translate('ui.cloud_account'), translate('ui.region'), translate('ui.applicant'),
    translate('ui.status'), translate('ui.management_takeover_created_at'), translate('ui.details')]
  const rows = page.items.map((item) => ({ key: item.id, cells: [
    item.name || item.asset_id, item.account || undefined, item.region || undefined, item.requester, takeoverStatuses[item.status],
    timestamp(item.created_at), <RowAction onClick={() => showTakeoverRecord(base, item.id)}>{translate('ui.view')}</RowAction>,
  ] }))
  return <CollectionPage {...page} onLoadNext={managementTakeoverHistory.loadNext}
    filters={<TakeoverFilters history filters={page.filters} onApply={managementTakeoverHistory.applyFilters} />}>
    <ConsoleTable columns={columns} rows={rows} />
  </CollectionPage>
}
