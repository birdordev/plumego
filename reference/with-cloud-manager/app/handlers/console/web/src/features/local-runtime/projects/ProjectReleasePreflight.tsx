import { useMemo } from 'react'
import { dateText } from '../format'
import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../delivery/api'
import { ConnectorPreflightPanel } from '../delivery/ConnectorPreflightPanel'
import { defineConnectorPreflight } from '../delivery/connector-preflight-api'
import { operationActionLabel } from '../delivery/labels'
import { matchesRollback, matchesRollbackPlan, type HistoryRollback } from './history-rollback'
import { ProjectDataRecovery } from './ProjectDataRecovery'
import { ProjectReleaseLimits, projectReleaseLimitInput } from './ProjectReleaseLimits'
import { projectReleaseTargets, projectServiceAction } from './release-schema'

export type ProjectPreflightMode = 'release' | 'service' | 'retire' | 'reclaim' | 'backup-data' | 'reclaim-data' | 'restore-data' | 'seed-data'

function projectPreflight(name: string, mode: ProjectPreflightMode, rollback?: HistoryRollback) {
  const matches = (action: string) => {
    if (mode === 'service') return projectServiceAction(action)
    if (mode === 'retire' || mode === 'reclaim' || mode === 'backup-data' || mode === 'reclaim-data' || mode === 'restore-data' || mode === 'seed-data') return action === mode
    return action === 'deploy' || action === 'rollback'
  }
  const api = defineConnectorPreflight('project-release', projectReleaseTargets,
    (plan) => plan.kind === 'site-project-release' && plan.target === name && matches(plan.action) && Boolean(plan.manifest) &&
      (!rollback || matchesRollbackPlan(rollback, plan)))
  return {
    ...api,
    async targets(connector: string, signal: AbortSignal) {
      const entries = await api.targets(connector, signal)
      return Object.fromEntries(Object.entries(entries).filter(([, target]) => target.name === name && matches(target.action) &&
        (!rollback || matchesRollback(rollback, target))))
    },
  }
}

export function ProjectReleasePreflight({ connector, project, mode, rollback, saved }: {
  connector: string; project: string; mode: ProjectPreflightMode; rollback?: HistoryRollback; saved: (operation: LocalOperation) => void;
}) {
  const api = useMemo(() => projectPreflight(project, mode, rollback), [project, mode, rollback])
  if (mode === 'reclaim-data' || mode === 'restore-data' || mode === 'seed-data') return <ProjectDataRecovery connector={connector} project={project}
    saved={saved} api={api} mode={mode} />
  if (mode === 'backup-data') return <ConnectorPreflightPanel connector={connector} saved={saved} api={api}
    labels={{
      title: translate('project_data_backup.action'),
      empty: translate('project_data_backup.no_targets'),
      target: translate('delivery.project_release_target'),
      prepare: translate('project_data_backup.preflight'),
      waiting: translate('delivery.project_service_waiting'),
      ineligible: translate('project_data_backup.ineligible'),
      unavailable: translate('delivery.project_service_unavailable'),
    }} option={(target) => target.version} />
  if (mode === 'reclaim') return <ConnectorPreflightPanel connector={connector} saved={saved} api={api}
    labels={{
      title: translate('project_reclaim.action'),
      empty: translate('project_reclaim.no_targets'),
      target: translate('delivery.project_release_target'),
      prepare: translate('project_reclaim.preflight'),
      waiting: translate('delivery.project_service_waiting'),
      ineligible: translate('project_reclaim.ineligible'),
      unavailable: translate('delivery.project_service_unavailable'),
    }} option={(target) => target.reclaim ? dateText(target.reclaim.protect_until) : target.version} />
  if (mode === 'retire') return <ConnectorPreflightPanel connector={connector} saved={saved} api={api}
    labels={{
      title: translate('project_retirement.action'),
      empty: translate('project_retirement.no_targets'),
      target: translate('delivery.project_release_target'),
      prepare: translate('project_retirement.preflight'),
      waiting: translate('delivery.project_service_waiting'),
      ineligible: translate('project_retirement.ineligible'),
      unavailable: translate('delivery.project_service_unavailable'),
    }} option={(target) => target.version} />
  const service = mode === 'service'
  return <ConnectorPreflightPanel connector={connector} saved={saved} api={api} extraInput={projectReleaseLimitInput}
    fields={(target, disabled) => <ProjectReleaseLimits target={target} disabled={disabled} />} labels={{
    title: rollback ? translate('delivery.history_rollback_title', rollback.version, rollback.operation) : service ? translate('delivery.project_service_workbench') : translate('delivery.project_release_workbench'),
    empty: rollback ? translate('delivery.history_rollback_missing') : service ? translate('delivery.project_service_no_targets') : translate('delivery.project_release_no_targets'),
    target: translate('delivery.project_release_target'),
    prepare: service ? translate('delivery.project_service_preflight') : translate('delivery.project_release_preflight'),
    waiting: service ? translate('delivery.project_service_waiting') : translate('delivery.project_release_waiting'),
    ineligible: service ? translate('delivery.project_service_ineligible') : translate('delivery.project_release_ineligible'),
    unavailable: service ? translate('delivery.project_service_unavailable') : translate('delivery.project_release_unavailable'),
  }} option={(target) => target.version + ' · ' + operationActionLabel('site-project-release', target.action)} />
}
