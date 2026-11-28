import { translate } from '../../../shared/i18n/runtime'
import { lazy, Suspense } from 'react'
import { projectURL } from '../../session/project'
import { openDetail } from '../../../shared/detail/store'
import type { DNSAsset } from './types'

const DNSRecordsPanel = lazy(() => import('./DNSRecordsPanel'))

export function canViewDNSRecords(asset: { kind: string; inventory_state: string }) {
  return asset.kind === 'dns-zone' && asset.inventory_state === 'observed'
}

export function showDNSRecords(asset: DNSAsset) {
  const base = projectURL()
  openDetail(translate('ui.public_network_dns_parsing_records'), (_stamp, signal) => (
    <Suspense fallback={<p role="status">{translate('ui.loading_dns_records')}</p>}>
      <DNSRecordsPanel base={base} signal={signal} asset={asset} />
    </Suspense>
  ))
}
