import { translate } from '../../../../shared/i18n/runtime'
import { ConsoleTable } from '../../../../shared/components/ConsoleTable'
import { ClusterSnapshotPanel } from '../ClusterSnapshotPanel'
import type { WorkloadCluster } from './view'
import { showWorkloadScale } from './ScaleForm'
import { readWorkloads } from './api'
import type { Workload } from './schema'
import { WorkloadStatusPanel } from './WorkloadStatusPanel'

const columns = [translate('ui.name'), translate('ui.namespace'), translate('ui.type'), translate('ui.number_of_expectations'), translate('ui.ready_b073db9c'), translate('ui.activities'), translate('ui.succeeded'), translate('ui.failed'), translate('ui.pause')]

function workloadRow(item: Workload, action?: { enabled: boolean; run: () => void }) {
  return {
    key: item.uid,
    cells: [item.name, item.namespace, item.kind, item.desired, item.ready, item.active,
      item.succeeded, item.failed, item.suspended === undefined ? '—' : item.suspended ? translate('ui.yes_b5141d3d') : translate('ui.yes'),
      ...(action ? [item.desired !== undefined && ['Deployment', 'StatefulSet'].includes(item.kind)
        ? <button type="button" disabled={!action.enabled} onClick={action.run}>{translate('ui.adjust_copy')}</button> : '—'] : [])],
  }
}

export default function WorkloadsPanel({ base, cluster, signal, canExecute }: { base: string; signal: AbortSignal; cluster: WorkloadCluster; canExecute: boolean }) {
  const canScale = canExecute && cluster.ownership_revision > 0
  return <>
    <WorkloadStatusPanel base={base} cluster={cluster} signal={signal} />
    <ClusterSnapshotPanel base={base} signal={signal} cluster={cluster} label={translate('ui.task_load')} read={readWorkloads}>
      {(items, snapshot, usable) => <ConsoleTable columns={canScale ? [...columns, translate('ui.operation')] : columns}
        rows={items.map((item) => workloadRow(item, canScale
          ? { enabled: usable, run: () => showWorkloadScale(base, cluster, snapshot, item) } : undefined))} />}
    </ClusterSnapshotPanel>
  </>
}
