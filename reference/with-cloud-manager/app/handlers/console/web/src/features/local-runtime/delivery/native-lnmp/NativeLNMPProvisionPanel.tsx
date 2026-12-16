import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../api'
import { ConnectorPreflightPanel } from '../ConnectorPreflightPanel'
import { defineConnectorPreflight } from '../connector-preflight-api'
import { nativeLNMPProvisionTargets } from './provision-schema'

const api = defineConnectorPreflight('lnmp-provision', nativeLNMPProvisionTargets,
  (plan) => plan.kind === 'site-native-lnmp-provision' && plan.action === 'provision')

export function NativeLNMPProvisionPanel({ connector, saved }: { connector: string; saved: (operation: LocalOperation) => void }) {
  return <ConnectorPreflightPanel connector={connector} saved={saved} api={api}
    labels={{
      title: translate('delivery.lnmp_provision'),
      empty: translate('delivery.lnmp_provision_no_targets'),
      target: translate('delivery.site_catalog'),
      prepare: translate('delivery.lnmp_provision_preflight'),
      waiting: translate('delivery.lnmp_provision_waiting'),
      ineligible: translate('delivery.lnmp_provision_ineligible'),
      unavailable: translate('delivery.lnmp_provision_unavailable'),
    }}
    option={(target) => `${target.site} · ${target.version} · ${target.identity.slice(0, 12)}`} />
}
