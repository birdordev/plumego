import { translate } from '../../../shared/i18n/runtime'
import { ProtectionReportPage, type ProtectionPageProps } from '../protection/ProtectionReportPage'
import { DatabaseProtectionResults } from './DatabaseProtectionResults'
import type { ProtectionAssetLink } from '../protection/ProtectionResults'
import { readDatabaseProtection } from './api'

const findings = [
  ['', translate('ui.all_databases')],
  ['backup_attention', translate('ui.backup_needs_attention')],
  ['recovery_attention', translate('ui.restore_window_needs_attention')],
  ['inventory_unavailable', translate('ui.asset_inventory_pending_confirmation')],
  ['refresh_failed', translate('ui.enable_schedule_refreshing_anomaly')],
] as const

export default function DatabaseProtectionPage({ assetLink, ...props }: ProtectionPageProps & { assetLink: ProtectionAssetLink }) {
  return <ProtectionReportPage {...props} path="database-protection" findings={findings} read={readDatabaseProtection}
    hint={translate('ui.the_finding_filter_affects_details_only_recovery_windows_come_fro')}
    loading={translate('ui.reading_database_restoration_security')}
    render={(report) => <DatabaseProtectionResults report={report} assetLink={assetLink} />} />
}
