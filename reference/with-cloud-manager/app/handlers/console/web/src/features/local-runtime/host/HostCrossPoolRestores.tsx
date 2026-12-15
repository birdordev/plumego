import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { operationActionLabel } from '../delivery/labels'
import { formatHostMetric } from './metrics'
import type { HostDetails } from './schema'
import type { useHostPlan } from './HostPlanPreview'

const statuses = {
  ready: () => translate('host_storage.thin_ready'),
  complete: () => translate('host_storage.cross_pool_complete'),
  incomplete: () => translate('host_storage.cross_pool_incomplete'),
  blocked: () => translate('host_storage.thin_restore_blocked'),
  unavailable: () => translate('host_storage.vg_unavailable'),
}

export function HostCrossPoolRestores({ groups, operation, showActions }: {
  groups: NonNullable<HostDetails['storage']>['volume_groups']
  operation: ReturnType<typeof useHostPlan>
  showActions: boolean
}) {
  const restores = Object.entries(groups ?? {}).flatMap(([group, item]) =>
    Object.entries(item.cross_pool_restores ?? {}).map(([name, restore]) => ({ group, name, restore })))
  if (!restores.length) return null
  return <section>
    <h5>{translate('host_storage.cross_pool_restores')}</h5>
    <ConsoleTable columns={[
      translate('host_storage.thin_restore_target'), translate('host_storage.thin_restore_source'),
      translate('host_storage.cross_pool_source_pool'), translate('host_storage.cross_pool_target_pool'),
      translate('host_storage.thin_capacity'), translate('ui.status'),
      ...(showActions ? [translate('ui.actions')] : []),
    ]} rows={restores.map(({ group, name, restore: { source, source_group, source_pool, target_pool, size_bytes, state, plan } }) => ({
      key: group + '/' + name,
      cells: [
        <bdi>{group} / {name}</bdi>, <bdi>{source}</bdi>, <bdi>{source_group ?? group} / {source_pool}</bdi>, <bdi>{group} / {target_pool}</bdi>,
        formatHostMetric(size_bytes, 'bytes'), statuses[state](),
        ...(showActions ? [plan && <button type="button" disabled={operation.pending} onClick={() => operation.choose(plan)}>
          {operationActionLabel(plan.kind, plan.action)}
        </button>] : []),
      ],
    }))} />
  </section>
}
