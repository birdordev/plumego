import { useState } from 'react'
import { sessionSnapshot } from '@/features/session/store'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { readNativeProjects } from './api'
import { ObservationAge, observedProjectState, projectStartupLabel } from './observation'
import { ProjectDetail } from './ProjectDetail'
import { ProjectRegistration } from './ProjectRegistration'
import type { LocalOperation } from '../delivery/api'

export function ProjectInventory({ connector, initialProject }: { connector: string; initialProject?: string }) {
  const target = connector + '/native-projects'
  const [project, setProject] = useState(initialProject ?? '')
  const [requested, setRequested] = useState<LocalOperation>()
  const [cursor, setCursor] = useState('')
  const [revision, refresh] = useState(0)
  const [registering, setRegistering] = useState(false)

  if (project) return <ProjectDetail key={connector + '/' + project} connector={connector} project={project} initialEntry={requested} close={() => {
    setProject('')
    setRequested(undefined)
    refresh((value) => value + 1)
  }} />
  return <section>
    <h3>{translate('delivery.native_projects')}</h3>
    <div className="row-actions">
      <button type="button" onClick={() => refresh((value) => value + 1)}>{translate('ui.refresh_list')}</button>
      {sessionSnapshot()?.project.role === 'admin' && <button type="button" aria-expanded={registering}
        onClick={() => setRegistering((value) => !value)}>{translate('project_registration.action')}</button>}
      {cursor && <button type="button" onClick={() => setCursor('')}>{translate('ui.back_to_first_page')}</button>}
    </div>
    {registering && <ProjectRegistration connector={connector} saved={(operation) => {
      setRegistering(false)
      setRequested(operation)
      setProject(operation.plan.target)
    }} />}
    <ProjectList key={revision + ':' + cursor} target={target + (cursor ? '?' + new URLSearchParams({ after: cursor }) : '')}
      select={setProject} next={setCursor} />
  </section>
}

function ProjectList({ target, select, next }: { target: string; select: (name: string) => void; next: (cursor: string) => void }) {
  const result = useResourceRead(target, readNativeProjects)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const data = result.data
  return <>
    <ObservationAge status={data.connector_status} observedAt={data.observed_at} />
    {data.items.length ? <ConsoleTable columns={[translate('ui.name'), translate('ui.status'), translate('delivery.project_current_version'),
      translate('host_service.boot_status')]}
      rows={data.items.map(({ name, observation }) => ({
        key: name,
        cells: [<button type="button" onClick={() => select(name)}>{name}</button>,
          observedProjectState(observation), observation?.current_version ?? '—', projectStartupLabel(observation?.startup)],
      }))} /> : <p>{translate('delivery.project_empty')}</p>}
    {data.next && <button type="button" onClick={() => next(data.next ?? '')}>{translate('ui.next_page')}</button>}
  </>
}
