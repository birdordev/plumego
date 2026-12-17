import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import { SnapshotResources } from '../SnapshotResources'
import { readSnapshot, type LocalResource } from '../api'
import type { ManagedContainerRuntime } from '../delivery/compose-catalog'
import { dateText } from '../format'

export function RuntimeInventory({ target, runtime }: { target: string; runtime: ManagedContainerRuntime }) {
  const [engine, setEngine] = useState('')
  const result = useResourceRead(target, readSnapshot)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { resources, observed_at } = result.data
  const engines = resources.filter((entry) => entry.kind === runtime + '-engine')
  if (engines.length === 0) return <p role="status">{translate('container_operations.no_engine_inventory')}</p>
  const selected = engines.find(({ id }) => id === engine)
  const visible = engineResources(resources, selected ? [selected] : engines)
  return <>
    <div className="filters">
      <label>{translate('container_operations.inventory_engine')}
        <select value={selected?.id ?? ''} onChange={(event) => setEngine(event.currentTarget.value)}>
          <option value="">{translate('container_operations.all_engines')}</option>
          {engines.map(({ id, name, kiri }) => <option key={id} value={id}>{kiri ? translate('ui.local_kiri_engine', name, kiri.version) : name}</option>)}
        </select>
      </label>
      <p>{translate('ui.operation_backlog_observed_at', dateText(observed_at))}</p>
    </div>
    <SnapshotResources key={selected?.id ?? ''} connector={target} resources={visible} />
  </>
}

function engineResources(resources: LocalResource[], engines: LocalResource[]) {
  const children = new Map<string, string[]>()
  for (const { id, parent } of resources) {
    if (!parent) continue
    const siblings = children.get(parent)
    if (siblings) siblings.push(id)
    else children.set(parent, [id])
  }
  const scope = new Set(engines.map(({ id }) => id))
  for (const id of scope) {
    for (const child of children.get(id) ?? []) scope.add(child)
  }
  return resources.filter(({ id }) => scope.has(id))
}
