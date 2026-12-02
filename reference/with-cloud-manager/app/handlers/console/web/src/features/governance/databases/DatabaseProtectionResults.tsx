import { translate } from '../../../shared/i18n/runtime'
import { ProtectionResults, type ProtectionAssetLink } from '../protection/ProtectionResults'
import type { DatabaseProtectionReport } from './api'

const labels = {
  summary: translate('ui.database_restoration_guarantee_summary'),
  details: translate('ui.database_restoration_security_details'),
  visible: translate('ui.visible_database'),
}

export function DatabaseProtectionResults({ report, assetLink }: { report: DatabaseProtectionReport; assetLink: ProtectionAssetLink }) {
  return <ProtectionResults report={report} assetLink={assetLink} labels={labels} />
}
