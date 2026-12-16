import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../api'
import { ConnectorPreflightPanel } from '../ConnectorPreflightPanel'
import { defineConnectorPreflight } from '../connector-preflight-api'
import { nativeLNMPPackageTargets } from './package-schema'

const api = defineConnectorPreflight('lnmp-package', nativeLNMPPackageTargets,
  (plan) => plan.kind === 'site-native-lnmp-package-install')

export function NativeLNMPPackagePanel({ connector, saved }: { connector: string; saved: (operation: LocalOperation) => void }) {
  return <ConnectorPreflightPanel connector={connector} saved={saved} api={api}
    labels={{
      title: translate('delivery.lnmp_packages'),
      empty: translate('delivery.lnmp_packages_no_targets'),
      target: translate('delivery.runtime_host'),
      prepare: translate('delivery.lnmp_packages_preflight'),
      waiting: translate('delivery.lnmp_packages_waiting'),
      ineligible: translate('delivery.lnmp_packages_ineligible'),
      unavailable: translate('delivery.lnmp_packages_unavailable'),
    }}
    option={(target) => target.host_sha256} />
}
