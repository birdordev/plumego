import { translate } from '@/shared/i18n/runtime'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { workspaceHref } from '@/shared/navigation/workspace-link'
import { sessionSnapshot } from '@/features/session/store'
import { ClusterSnapshotPanel } from '../ClusterSnapshotPanel'
import type { WorkloadCluster } from './view'
import { showWorkloadScale } from './ScaleForm'
import { showWorkloadRestart } from './RestartForm'
import { readWorkloads } from './api'
import type { Workload } from './schema'
import { WorkloadStatusPanel } from './WorkloadStatusPanel'
import { CronJobScheduleCell, cronJobRunLabels } from './CronJobScheduleCell'
import { showCronJobSuspension } from './CronJobSuspensionForm'

const columns = [translate('ui.name'), translate('ui.namespace'), translate('ui.type'), translate('ui.number_of_expectations'), translate('ui.ready_b073db9c'), translate('ui.activities'), translate('ui.succeeded'), translate('ui.failed'), translate('ui.pause'), translate('ui.kubernetes_workload_status'), translate('ui.kubernetes_job_cron_owner'), translate('kubernetes.cronjobs.schedule')]

const rolloutLabels = {
  deadline_exceeded: translate('ui.kubernetes_deployment_rollout_deadline'),
  complete: translate('ui.kubernetes_rollout_complete'),
  scaled_to_zero: translate('ui.kubernetes_rollout_scaled_to_zero'),
}

const jobLabels = {
  complete: translate('ui.kubernetes_job_complete'),
  failed: translate('ui.kubernetes_job_failed'),
}

function workloadRow(item: Workload, monitor?: string, action?: { enabled: boolean; scale: () => void; restart: () => void; suspend?: () => void }) {
  const canScale = item.desired !== undefined && (item.kind === 'Deployment' || item.kind === 'StatefulSet')
  const canRestart = Boolean(item.generation && item.desired && item.desired <= 100)
  const cronRun = item.cron_job?.latest_run
  const state = cronRun ? cronJobRunLabels[cronRun.state]
    : item.job?.state ? jobLabels[item.job.state]
    : item.rollout_state ? rolloutLabels[item.rollout_state] : '—'
  return {
    key: item.uid,
    cells: [monitor ? <div>{item.name}<small className="minor"><a href={monitor}>{translate('pod.title')}</a></small></div> : item.name,
      item.namespace, item.kind, item.desired, item.ready, item.active,
      item.succeeded, item.failed, item.suspended === undefined ? '—' : item.suspended ? translate('ui.yes_b5141d3d') : translate('ui.yes'),
      state, item.job?.cron_job?.name, item.cron_job ? <CronJobScheduleCell cron={item.cron_job} /> : '—',
      ...(action ? [canScale ? <div className="row-actions">
        <button type="button" disabled={!action.enabled} onClick={action.scale}>{translate('ui.adjust_copy')}</button>
        {canRestart && <button type="button" disabled={!action.enabled} onClick={action.restart}>{translate('kubernetes.restart.title')}</button>}
      </div> : action.suspend && item.generation
        ? <button type="button" disabled={!action.enabled} onClick={action.suspend}>{item.suspended
          ? translate('kubernetes.cronjobs.resume') : translate('kubernetes.cronjobs.pause')}</button>
        : '—'] : [])],
  }
}

export default function WorkloadsPanel({ base, cluster, signal, canExecute }: { base: string; signal: AbortSignal; cluster: WorkloadCluster; canExecute: boolean }) {
  const canMutate = canExecute && cluster.ownership_revision > 0
  const project = sessionSnapshot()?.project.id
  function monitor(item: Workload) {
    if (!project || cluster.provider !== 'kubernetes-site') return undefined
    const filters = new URLSearchParams({ cluster: cluster.id, namespace: item.namespace })
    if (['DaemonSet', 'StatefulSet', 'Job'].includes(item.kind)) filters.set('owner', item.uid)
    return workspaceHref(project, 'pod-monitor', filters.toString())
  }
  return <>
    <WorkloadStatusPanel base={base} cluster={cluster} signal={signal} />
    <ClusterSnapshotPanel base={base} signal={signal} cluster={cluster} label={translate('ui.task_load')} read={readWorkloads}>
      {(items, snapshot, usable) => <ConsoleTable columns={canMutate ? [...columns, translate('ui.operation')] : columns}
        rows={items.map((item) => workloadRow(item, monitor(item), canMutate
          ? { enabled: usable, scale: () => showWorkloadScale(base, cluster, snapshot, item),
            restart: () => showWorkloadRestart(base, cluster, snapshot, item),
            suspend: cluster.provider === 'kubernetes-site' && item.kind === 'CronJob'
              ? () => showCronJobSuspension(base, cluster, snapshot, item) : undefined } : undefined))} />}
    </ClusterSnapshotPanel>
  </>
}
