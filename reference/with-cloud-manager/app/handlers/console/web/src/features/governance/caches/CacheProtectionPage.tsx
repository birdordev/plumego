import { translate } from '../../../shared/i18n/runtime'
import { ProtectionReportPage, type ProtectionPageProps } from '../protection/ProtectionReportPage'
import { ProtectionResults, type ProtectionAssetLink } from '../protection/ProtectionResults'
import { readCacheProtection } from './api'

const findings = [
  ['', translate('ui.cache_protection_all')],
  ['backup_attention', translate('ui.backup_needs_attention')],
  ['inventory_unavailable', translate('ui.asset_inventory_pending_confirmation')],
  ['refresh_failed', translate('ui.enable_schedule_refreshing_anomaly')],
] as const

const labels = {
  summary: translate('ui.cache_protection_summary'),
  details: translate('ui.cache_protection_details'),
  visible: translate('ui.cache_protection_visible'),
}

export default function CacheProtectionPage({ assetLink, ...props }: ProtectionPageProps & { assetLink: ProtectionAssetLink }) {
  return <ProtectionReportPage {...props} path="cache-protection" findings={findings} read={readCacheProtection}
    hint={translate('ui.cache_protection_hint')} loading={translate('ui.cache_protection_reading')}
    render={(report) => <ProtectionResults report={report} assetLink={assetLink} labels={labels} />} />
}
