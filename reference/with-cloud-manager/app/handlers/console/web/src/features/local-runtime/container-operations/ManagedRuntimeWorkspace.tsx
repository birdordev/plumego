import { useState } from 'react'
import { ContainerSourceLinks } from '@/features/container-monitor/ContainerSourceLinks'
import { translate } from '@/shared/i18n/runtime'
import { workspaceHref } from '@/shared/navigation/workspace-link'
import type { LocalOperation } from '../delivery/api'
import { ComposeCatalogPanel } from '../delivery/compose/ComposeCatalogPanel'
import type { ManagedContainerRuntime } from '../delivery/compose-catalog'
import { ContainerLifecyclePanel } from '../delivery/container-lifecycle/ContainerLifecyclePanel'
import { EngineResourcesPanel } from '../delivery/engine-resources/EngineResourcesPanel'
import { resourceAPIs } from '../delivery/engine-resources/api'
import { RegistrySettingsPanel } from '../registries/RegistrySettingsPanel'
import { RuntimeInventory } from './RuntimeInventory'

type Workflow = 'inventory' | 'compose' | 'container' | 'resources' | 'monitoring' | 'registries'
type Props = { base: string; project: string; connector: string; admin: boolean; runtime: ManagedContainerRuntime }

const titles: Record<Exclude<Workflow, 'resources'>, string> = {
  inventory: translate('ui.inventory'),
  compose: translate('delivery.compose_catalog'),
  container: translate('delivery.container_lifecycle'),
  registries: translate('registries.title'),
  monitoring: translate('container_monitor.title'),
}

export function ManagedRuntimeWorkspace({ base, project, connector, admin, runtime }: Props) {
  const [view, setView] = useState<Workflow>('inventory')
  const [submitted, setSubmitted] = useState<LocalOperation>()
  const target = base + '/local-connectors/' + encodeURIComponent(connector)
  const delivery = new URLSearchParams({ connector, delivery: '1' })
  const workflows: Workflow[] = ['inventory', 'registries']
  if (runtime === 'docker') workflows.push('monitoring')
  if (admin) {
    workflows.push('compose', 'container', 'resources')
  }
  const activeView = workflows.includes(view) ? view : 'inventory'
  if (submitted) delivery.set('operation', submitted.id)

  return <section className="container-operations-panel">
    {workflows.length > 1 ? <div className="container-operations-switch" role="group" aria-label={translate('container_operations.workflow')}>
      {workflows.map((option) => <button key={option} type="button" aria-pressed={option === activeView}
        onClick={() => setView(option)}>{option === 'resources' ? resourceAPIs[runtime].title : titles[option]}</button>)}
    </div> : null}
    <div className="row-actions">
      <a href={workspaceHref(project, 'local-runtime', delivery.toString())}>
        {submitted ? translate('container_operations.open_operation', submitted.id) : translate('container_operations.history')}
      </a>
    </div>
    {activeView === 'inventory' ? <RuntimeInventory target={target} runtime={runtime} /> : null}
    {activeView === 'monitoring' ? <ContainerSourceLinks base={base} project={project} connector={connector} runtime="docker" /> : null}
    {activeView === 'compose' ? <ComposeCatalogPanel connector={target} saved={setSubmitted} runtime={runtime} /> : null}
    {activeView === 'container' ? <ContainerLifecyclePanel connector={target} saved={setSubmitted} runtime={runtime} /> : null}
    {activeView === 'registries' ? <RegistrySettingsPanel connector={target} admin={admin} /> : null}
    {activeView === 'resources' ? <EngineResourcesPanel connector={target} runtime={runtime} saved={setSubmitted} /> : null}
  </section>
}
