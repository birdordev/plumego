import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { dateText } from '@/shared/display/monitoring-values'
import { translate } from '@/shared/i18n/runtime'
import { operationActionLabel } from '../delivery/labels'
import { formatHostMetric } from './metrics'
import type { HostDetails } from './schema'
import type { useHostPlan } from './HostPlanPreview'

const statuses = {
  protected: () => translate('host_storage.snapshot_retention_protected'),
  ready: () => translate('host_storage.snapshot_retention_expired'),
  blocked: () => translate('host_storage.snapshot_retention_blocked'),
  removed: () => translate('host_storage.snapshot_retention_removed'),
  unavailable: () => translate('host_storage.vg_unavailable'),
}

export function HostSnapshotRetention({ groups, operation, showActions }: {
  groups: NonNullable<HostDetails['storage']>['volume_groups']
  operation: ReturnType<typeof useHostPlan>
  showActions: boolean
}) {
  const snapshots = Object.entries(groups ?? {}).flatMap(([group, item]) =>
    Object.entries(item.thin_snapshot_retention ?? {}).map(([name, snapshot]) => ({ group, name, snapshot })))
  if (!snapshots.length) return null
  return <section>
    <h5>{translate('host_storage.snapshot_retention')}</h5>
    <ConsoleTable columns={[
      translate('host_storage.thin_snapshot'), translate('host_storage.thin_pool'),
      translate('host_storage.snapshot_retain_until'), translate('host_storage.thin_capacity'), translate('ui.status'),
      ...(showActions ? [translate('ui.actions')] : []),
    ]} rows={snapshots.map(({ group, name, snapshot: { pool, retain_until, size_bytes, state, plan } }) => ({
      key: group + '/' + name,
      cells: [
        <bdi>{group} / {name}</bdi>, <bdi>{pool}</bdi>, <time dateTime={retain_until}>{dateText(retain_until)}</time>,
        formatHostMetric(size_bytes, 'bytes'), statuses[state](),
        ...(showActions ? [plan && <button type="button" disabled={operation.pending} onClick={() => operation.choose(plan)}>
          {operationActionLabel(plan.kind, plan.action)}
        </button>] : []),
      ],
    }))} />
  </section>
}
