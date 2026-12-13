import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../api'
import { ConnectorPreflightPanel } from '../ConnectorPreflightPanel'
import { defineConnectorPreflight } from '../connector-preflight-api'
import { runtimeTargets } from './schema'

const api = defineConnectorPreflight('project-runtime', runtimeTargets,
  (plan) => plan.kind === 'site-project-runtime-install' && Boolean(plan.generation))

export function RuntimeInstallPanel({ connector, saved }: {
  connector: string
  saved: (operation: LocalOperation) => void
}) {
  return <ConnectorPreflightPanel connector={connector} saved={saved} api={api} labels={{
    title: translate('delivery.project_runtime_install'),
    empty: translate('delivery.runtime_catalog_empty'),
    target: translate('delivery.runtime_catalog_target'),
    prepare: translate('delivery.runtime_catalog_prepare'),
    waiting: translate('delivery.runtime_catalog_waiting'),
    ineligible: translate('delivery.runtime_catalog_ineligible'),
    unavailable: translate('delivery.runtime_catalog_unavailable'),
  }} option={(target) => [target.kind, target.version, target.arch].join(' · ')} />
}
