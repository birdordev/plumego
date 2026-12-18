import { workspaceHref } from '@/shared/navigation/workspace-link'
import { z } from 'zod'
import { translate } from '@/shared/i18n/runtime'
import { ContainerSourceLinks } from '@/features/container-monitor/ContainerSourceLinks'
import { ConnectorPicker } from './ConnectorPicker'
import { ManagedRuntimeWorkspace } from './ManagedRuntimeWorkspace'
import './styles.css'

const runtimes = z.enum(['docker', 'podman', 'containerd'])
const connectorID = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/u)
const names: Record<z.infer<typeof runtimes>, string> = { docker: 'Docker', podman: 'Podman', containerd: 'Colima containerd' }

type Props = {
  base: string; project: string; admin: boolean; filters: string
  commitFilters: (filters: string) => string
}

export default function ContainerOperationsPage({ base, project, admin, filters, commitFilters }: Props) {
  const query = new URLSearchParams(filters)
  const connector = connectorID.safeParse(query.get('connector')).data ?? ''
  const runtime = runtimes.safeParse(query.get('runtime')).data ?? 'docker'
  const connectors = base + '/local-connectors'
  function update(nextConnector: string, nextRuntime: z.infer<typeof runtimes>) {
    const next = new URLSearchParams({ runtime: nextRuntime })
    if (nextConnector) next.set('connector', nextConnector)
    commitFilters(next.toString())
  }

  return <div className="container-operations">
    <ConnectorPicker key={connectors} base={connectors} connector={connector} select={(next) => update(next, runtime)} />
    {connector ? <>
      <div className="container-operations-switch" role="group" aria-label={translate('container_operations.runtime')}>
        {runtimes.options.map((option) => <button key={option} type="button" aria-pressed={runtime === option}
          onClick={() => update(connector, option)}>{names[option]}</button>)}
        <a href={workspaceHref(project, 'site-kiri', new URLSearchParams({ connector }).toString())}>{translate('site.site-kiri')}</a>
      </div>
      {runtime === 'containerd' ? <section className="container-operations-panel">
        <h2>{translate('container_monitor.title')}</h2>
        <p className="minor">{translate('container_operations.containerd_scope')}</p>
        <ContainerSourceLinks key={base + ':' + connector} base={base} project={project} connector={connector} runtime={runtime} />
      </section> : <ManagedRuntimeWorkspace key={base + ':' + connector + ':' + runtime} base={base} project={project}
        admin={admin} connector={connector} runtime={runtime} />}
    </> : null}
  </div>
}
