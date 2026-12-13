import { useMemo } from 'react'
import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../delivery/api'
import { ConnectorPreflightPanel } from '../delivery/ConnectorPreflightPanel'
import { defineConnectorPreflight } from '../delivery/connector-preflight-api'
import { operationActionLabel } from '../delivery/labels'
import { projectReleaseTargets } from './release-schema'

function projectPreflight(name: string) {
  const api = defineConnectorPreflight('project-release', projectReleaseTargets,
    (plan) => plan.kind === 'site-project-release' && plan.target === name && Boolean(plan.manifest))
  return {
    ...api,
    async targets(connector: string, signal: AbortSignal) {
      const entries = await api.targets(connector, signal)
      return Object.fromEntries(Object.entries(entries).filter(([, target]) => target.name === name))
    },
  }
}

export function ProjectReleasePreflight({ connector, project, saved }: { connector: string; project: string; saved: (operation: LocalOperation) => void }) {
  const api = useMemo(() => projectPreflight(project), [project])
  return <ConnectorPreflightPanel connector={connector} saved={saved} api={api} labels={{
    title: translate('delivery.project_release_workbench'),
    empty: translate('delivery.project_release_no_targets'),
    target: translate('delivery.project_release_target'),
    prepare: translate('delivery.project_release_preflight'),
    waiting: translate('delivery.project_release_waiting'),
    ineligible: translate('delivery.project_release_ineligible'),
    unavailable: translate('delivery.project_release_unavailable'),
  }} option={(target) => target.version + ' · ' + operationActionLabel('site-project-release', target.action)} />
}
