import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../api'
import { composeCatalogTargets } from '../compose-catalog'
import { ConnectorPreflightPanel } from '../ConnectorPreflightPanel'
import { defineConnectorPreflight } from '../connector-preflight-api'
import { operationActionLabel } from '../labels'
import { siteTemplateLabel } from '../site-catalog'

const api = defineConnectorPreflight('compose', composeCatalogTargets, (plan) => plan.kind === 'compose' && Boolean(plan.manifest))

export function ComposeCatalogPanel({ connector, saved }: { connector: string; saved: (operation: LocalOperation) => void }) {
  return <ConnectorPreflightPanel connector={connector} saved={saved} api={api} labels={{
    title: translate('delivery.compose_catalog'),
    empty: translate('delivery.compose_catalog_empty'),
    target: translate('delivery.site_target'),
    prepare: translate('delivery.compose_catalog_prepare'),
    waiting: translate('delivery.compose_catalog_waiting'),
    ineligible: translate('delivery.compose_catalog_ineligible'),
    unavailable: translate('delivery.compose_catalog_unavailable'),
  }} option={(target) => [
    target.project + ' / ' + target.version,
    siteTemplateLabel(target.template),
    target.runtime === 'docker' ? 'Docker' : 'Podman',
    operationActionLabel('compose', target.action),
  ].join(' · ')} />
}
