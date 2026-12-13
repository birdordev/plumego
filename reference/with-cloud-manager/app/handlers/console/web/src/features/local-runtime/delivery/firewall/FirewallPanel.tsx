import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../api'
import { ConnectorPreflightPanel } from '../ConnectorPreflightPanel'
import { defineConnectorPreflight } from '../connector-preflight-api'
import { firewallTargets } from './schema'

const api = defineConnectorPreflight('firewall', firewallTargets, (plan) => plan.kind === 'site-firewall' && Boolean(plan.manifest))

export function FirewallPanel({ connector, saved }: { connector: string; saved: (operation: LocalOperation) => void }) {
  return <ConnectorPreflightPanel connector={connector} saved={saved} api={api} labels={{
    title: translate('firewall.workbench'),
    empty: translate('firewall.no_targets'),
    target: translate('firewall.select_target'),
    prepare: translate('firewall.preflight'),
    waiting: translate('firewall.preflight_waiting'),
    ineligible: translate('firewall.preflight_ineligible'),
    unavailable: translate('firewall.preflight_unavailable'),
  }} option={(target) => target.name + ' / ' + target.version} />
}
