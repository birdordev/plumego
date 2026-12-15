import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../api'
import { ConnectorPreflightPanel } from '../ConnectorPreflightPanel'
import { defineConnectorPreflight } from '../connector-preflight-api'
import { gatewayReleaseTargets } from './schema'

const api = defineConnectorPreflight('gateway-release', gatewayReleaseTargets,
  (plan) => plan.kind === 'site-gateway' && (plan.action === 'apply' || plan.action === 'adopt') && Boolean(plan.manifest))

export function GatewayReleasePanel({ connector, saved }: { connector: string; saved: (operation: LocalOperation) => void }) {
  return <ConnectorPreflightPanel connector={connector} saved={saved} api={api} labels={{
    title: translate('gateway_release.title'),
    empty: translate('gateway_release.empty'),
    target: translate('gateway_release.target'),
    prepare: translate('gateway_release.preflight'),
    waiting: translate('gateway_release.waiting'),
    ineligible: translate('gateway_release.ineligible'),
    unavailable: translate('gateway_release.unavailable'),
  }} option={(target) => translate('gateway_access.profile', target.name, target.version)} />
}
