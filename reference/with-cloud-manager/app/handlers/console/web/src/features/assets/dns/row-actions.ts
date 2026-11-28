import { translate } from '../../../shared/i18n/runtime'
import type { ListAssetActions } from '../row-action'
import { canViewDNSRecords, showDNSRecords } from './records'

export const dnsActions: ListAssetActions = (asset) => canViewDNSRecords(asset)
  ? [{ label: translate('ui.view_parsing_records'), run: () => showDNSRecords(asset) }]
  : []
