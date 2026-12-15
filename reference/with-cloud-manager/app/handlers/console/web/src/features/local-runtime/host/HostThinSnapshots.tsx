import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { operationActionLabel } from '../delivery/labels'
import { formatHostMetric } from './metrics'
import type { HostDetails } from './schema'
import type { useHostPlan } from './HostPlanPreview'

const statuses = {
  ready: () => translate('host_storage.thin_ready'),
  present: () => translate('host_storage.thin_snapshot_present'),
  blocked: () => translate('host_storage.thin_snapshot_blocked'),
  unavailable: () => translate('host_storage.vg_unavailable'),
}

export function HostThinSnapshots({ groups, operation, showActions }: {
  groups: NonNullable<HostDetails['storage']>['volume_groups']
  operation: ReturnType<typeof useHostPlan>
  showActions: boolean
}) {
  const snapshots = Object.entries(groups ?? {}).flatMap(([group, item]) => Object.entries(item.thin_snapshots ?? {})
    .map(([name, snapshot]) => ({ group, name, snapshot })))
  if (!snapshots.length) return null
  return <>
    <h5>{translate('host_storage.thin_snapshots')}</h5>
    <ConsoleTable columns={[
      translate('host_storage.thin_snapshot'), translate('host_storage.thin_snapshot_origin'),
      translate('host_storage.thin_pool'), translate('host_storage.thin_capacity'), translate('ui.status'),
      ...(showActions ? [translate('ui.actions')] : []),
    ]} rows={snapshots.map(({ group, name, snapshot: { pool, origin, size_bytes, state, plan } }) => ({
      key: group + '/' + name,
      cells: [
        <bdi>{group} / {name}</bdi>, <bdi>{origin}</bdi>, <bdi>{pool}</bdi>,
        formatHostMetric(size_bytes, 'bytes'), statuses[state](),
        ...(showActions ? [plan && <button type="button" disabled={operation.pending} onClick={() => operation.choose(plan)}>
          {operationActionLabel(plan.kind, plan.action)}
        </button>] : []),
      ],
    }))} />
  </>
}
