import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../api'
import { ConnectorPreflightPanel } from '../ConnectorPreflightPanel'
import { certificatePreflightAPI, type CertificateMode } from './api'

type Props = { connector: string; mode: CertificateMode; saved: (operation: LocalOperation) => void }

export function CertificatePanel({ connector, mode, saved }: Props) {
  const acme = mode === 'automate'
  return <ConnectorPreflightPanel key={mode} connector={connector} saved={saved} api={certificatePreflightAPI[mode]}
    labels={{
      title: acme ? translate('certificates.acme_enable') : translate('certificates.binding'),
      empty: acme ? translate('certificates.acme_no_targets') : translate('certificates.no_targets'),
      target: acme ? translate('certificates.acme_select_target') : translate('certificates.select_target'),
      prepare: acme ? translate('certificates.acme_preflight') : translate('certificates.preflight'),
      waiting: acme ? translate('certificates.acme_waiting') : translate('certificates.waiting'),
      ineligible: translate('certificates.ineligible'),
      unavailable: acme ? translate('certificates.acme_preflight_unavailable') : translate('certificates.preflight_unavailable'),
    }}
    compare={(left, right) => left.domain.localeCompare(right.domain) || left.gateway.localeCompare(right.gateway) ||
      left.version.localeCompare(right.version)}
    option={(item) => item.self_signed ? translate('certificates.self_signed_target', item.domain, item.version, item.gateway) :
      item.previous_account_version ? translate('certificate_rotation.option', item.domain, item.previous_account_version, item.version) :
        translate('certificates.target_option', item.domain, item.version, item.gateway)} />
}
