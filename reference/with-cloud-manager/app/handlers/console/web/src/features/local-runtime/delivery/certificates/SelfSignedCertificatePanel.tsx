import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../api'
import { ConnectorPreflightPanel } from '../ConnectorPreflightPanel'
import { selfSignedCertificatePreflightAPI } from './api'

export function SelfSignedCertificatePanel({ connector, saved }: { connector: string; saved: (operation: LocalOperation) => void }) {
  return <ConnectorPreflightPanel connector={connector} saved={saved} api={selfSignedCertificatePreflightAPI}
    labels={{
      title: translate('certificate_generation.open'),
      empty: translate('certificate_generation.empty'),
      target: translate('certificate_generation.target'),
      prepare: translate('certificate_generation.prepare'),
      waiting: translate('certificate_generation.waiting'),
      ineligible: translate('certificates.ineligible'),
      unavailable: translate('certificate_generation.unavailable'),
    }}
    compare={(left, right) => left.domain.localeCompare(right.domain) || left.version.localeCompare(right.version)}
    option={(item) => translate('certificate_generation.target_option', item.domain, item.version, item.gateway, item.valid_days)} />
}
