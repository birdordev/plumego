import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { operationActionLabel } from '../delivery/labels'
import { formatHostMetric } from './metrics'
import type { useHostPlan } from './HostPlanPreview'
import type { HostDetails } from './schema'

const statuses = {
  absent: () => translate('host_storage.vg_absent'),
  present: () => translate('host_storage.vg_present'),
  'in-use': () => translate('host_storage.vg_in_use'),
  unavailable: () => translate('host_storage.vg_unavailable'),
}

const thinStatuses = {
  ready: () => translate('host_storage.thin_ready'),
  present: () => translate('host_storage.thin_present'),
  blocked: () => translate('host_storage.thin_blocked'),
  unavailable: () => translate('host_storage.vg_unavailable'),
}

export function HostVolumeGroups({ groups, operation, showActions }: {
  groups: NonNullable<HostDetails['storage']>['volume_groups']
  operation: ReturnType<typeof useHostPlan>
  showActions: boolean
}) {
  const entries = Object.entries(groups ?? {})
  const thinVolumes = entries.flatMap(([group, item]) => Object.entries(item.thin_volumes ?? {})
    .map(([name, volume]) => ({ group, name, volume })))
  if (!entries.length) return null
  return <>
    <h5>{translate('host_storage.volume_groups')}</h5>
    <ConsoleTable columns={[
      translate('host_storage.volume_group'), translate('ui.status'),
      ...(showActions ? [translate('ui.actions')] : []),
    ]} rows={entries.map(([name, { state, plan }]) => ({
      key: name,
      cells: [
        <bdi>{name}</bdi>, statuses[state](),
        ...(showActions ? [plan && <button type="button" disabled={operation.pending} onClick={() => operation.choose(plan)}>
          {operationActionLabel(plan.kind, plan.action)}
        </button>] : []),
      ],
    }))} />
    {thinVolumes.length > 0 && <>
      <h5>{translate('host_storage.thin_volumes')}</h5>
      <ConsoleTable columns={[
        translate('host_storage.thin_volume'), translate('host_storage.thin_pool'), translate('host_storage.thin_capacity'),
        translate('ui.status'), ...(showActions ? [translate('ui.actions')] : []),
      ]} rows={thinVolumes.map(({ group, name, volume: { plan, pool, size_bytes, state } }) => ({
        key: group + '/' + name,
        cells: [
          <bdi>{group} / {name}</bdi>, <bdi>{pool}</bdi>, formatHostMetric(size_bytes, 'bytes'), thinStatuses[state](),
          ...(showActions ? [plan && <button type="button" disabled={operation.pending}
            onClick={() => operation.choose(plan)}>
            {operationActionLabel(plan.kind, plan.action)}
          </button>] : []),
        ],
      }))} />
    </>}
  </>
}
