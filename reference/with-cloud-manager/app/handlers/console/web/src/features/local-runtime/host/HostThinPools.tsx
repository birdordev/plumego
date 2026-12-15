import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { operationActionLabel } from '../delivery/labels'
import { formatHostMetric } from './metrics'
import type { HostDetails } from './schema'
import type { useHostPlan } from './HostPlanPreview'

const statuses = {
  'retire-blocked': () => translate('host_storage.thin_pool_retire_blocked'),
  retired: () => translate('host_storage.thin_pool_retire_absent'),
  absent: () => translate('host_storage.vg_absent'),
  ready: () => translate('host_storage.thin_ready'),
  current: () => translate('host_storage.thin_pool_current'),
  blocked: () => translate('host_storage.thin_pool_blocked'),
  unavailable: () => translate('host_storage.vg_unavailable'),
}

export function HostThinPools({ groups, operation, showActions }: {
  groups: NonNullable<HostDetails['storage']>['volume_groups']
  operation: ReturnType<typeof useHostPlan>
  showActions: boolean
}) {
  const pools = Object.entries(groups ?? {}).flatMap(([group, item]) => Object.entries(item.thin_pools ?? {})
    .map(([name, pool]) => ({ group, name, pool })))
  if (!pools.length) return null
  return <>
    <h5>{translate('host_storage.thin_pools')}</h5>
    <ConsoleTable columns={[
      translate('host_storage.thin_pool'), translate('host_storage.thin_pool_data'),
      translate('host_storage.thin_pool_metadata'), translate('ui.status'),
      ...(showActions ? [translate('ui.actions')] : []),
    ]} rows={pools.map(({ group, name, pool: { uuid, data_bytes, metadata_bytes, state, plan } }) => ({
      key: group + '/' + name,
      cells: [
        <><bdi>{group} / {name}</bdi>{uuid && <div><small><bdi>{uuid}</bdi></small></div>}</>,
        formatHostMetric(data_bytes, 'bytes'), formatHostMetric(metadata_bytes, 'bytes'), statuses[state](),
        ...(showActions ? [plan && <button type="button" disabled={operation.pending} onClick={() => operation.choose(plan)}>
          {operationActionLabel(plan.kind, plan.action)}
        </button>] : []),
      ],
    }))} />
  </>
}
