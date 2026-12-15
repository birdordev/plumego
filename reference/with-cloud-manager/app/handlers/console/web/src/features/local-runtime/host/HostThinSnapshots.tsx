import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { operationActionLabel } from '../delivery/labels'
import { formatHostMetric } from './metrics'
import type { HostDetails } from './schema'
import type { useHostPlan } from './HostPlanPreview'

const snapshotLabels = {
  title: () => translate('host_storage.thin_snapshots'),
  target: () => translate('host_storage.thin_snapshot'),
  source: () => translate('host_storage.thin_snapshot_origin'),
  present: () => translate('host_storage.thin_snapshot_present'),
  blocked: () => translate('host_storage.thin_snapshot_blocked'),
} as const

const restoreLabels = {
  title: () => translate('host_storage.thin_restores'),
  target: () => translate('host_storage.thin_restore_target'),
  source: () => translate('host_storage.thin_restore_source'),
  present: () => translate('host_storage.thin_restore_present'),
  blocked: () => translate('host_storage.thin_restore_blocked'),
} as const

export function HostThinSnapshots({ groups, operation, showActions }: {
  groups: NonNullable<HostDetails['storage']>['volume_groups']
  operation: ReturnType<typeof useHostPlan>
  showActions: boolean
}) {
  const snapshots = Object.entries(groups ?? {}).flatMap(([group, item]) => Object.entries(item.thin_snapshots ?? {})
    .map(([name, snapshot]) => ({ group, name, snapshot })))
  return [false, true].map((restore) => {
    const entries = snapshots.filter(({ snapshot }) => Boolean(snapshot.restore) === restore)
    if (!entries.length) return null
    const labels = restore ? restoreLabels : snapshotLabels
    const statuses = {
      ready: () => translate('host_storage.thin_ready'), present: labels.present, blocked: labels.blocked,
      unavailable: () => translate('host_storage.vg_unavailable'),
    } as const
    return <section key={String(restore)}>
      <h5>{labels.title()}</h5>
      <ConsoleTable columns={[
        labels.target(), labels.source(),
        translate('host_storage.thin_pool'), translate('host_storage.thin_capacity'), translate('ui.status'),
        ...(showActions ? [translate('ui.actions')] : []),
      ]} rows={entries.map(({ group, name, snapshot: { pool, origin, size_bytes, state, plan } }) => ({
        key: group + '/' + name,
        cells: [
          <bdi>{group} / {name}</bdi>, <bdi>{origin}</bdi>, <bdi>{pool}</bdi>,
          formatHostMetric(size_bytes, 'bytes'), statuses[state](),
          ...(showActions ? [plan && <button type="button" disabled={operation.pending} onClick={() => operation.choose(plan)}>
            {operationActionLabel(plan.kind, plan.action)}
          </button>] : []),
        ],
      }))} />
    </section>
  })
}
