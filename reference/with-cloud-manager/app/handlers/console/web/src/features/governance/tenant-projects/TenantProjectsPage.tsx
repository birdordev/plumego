import { useState } from 'react'
import type { Profile } from '../../session/store'
import { requestErrorMessage } from '../../../shared/api/requests'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { translate } from '../../../shared/i18n/runtime'
import { tenantTabQuery, workspaceHref } from '../../../shared/navigation/workspace-link'
import { roles } from '../members/roles'
import { readTenantProjects } from './api'
import { openProjectOrganizationForm } from './ProjectOrganizationForm'
import { openTenantProjectCreate } from './TenantProjectCreate'
import { TenantAdministrationAudit } from './TenantAdministrationAudit'
import { TenantOrganizations } from './TenantOrganizations'
import { useTenantRead } from './useTenantRead'

type TenantView = 'projects' | 'organizations' | 'audit'

function readTenantView(): TenantView {
  const tab = new URLSearchParams(window.location.search).get(tenantTabQuery)
  return tab === 'organizations' || tab === 'audit' ? tab : 'projects'
}

export default function TenantProjectsPage({ profile, expireSession }: { profile: Profile; expireSession: () => void }) {
  const [view, setView] = useState(readTenantView)
  const openTab = (tab: TenantView) => {
    if (tab === view) return
    const url = new URL(window.location.href)
    if (tab === 'projects') url.searchParams.delete(tenantTabQuery)
    else url.searchParams.set(tenantTabQuery, tab)
    window.history.replaceState(null, '', url)
    setView(tab)
  }
  const tenant = '/v1/tenants/' + encodeURIComponent(profile.tenant)
  return <>
    <div className="view-switcher" role="group" aria-label={translate('ui.tenant_project_management')}>
      <button type="button" aria-pressed={view === 'projects'} onClick={() => openTab('projects')}>{translate('ui.tenant_project_directory')}</button>
      <button type="button" aria-pressed={view === 'organizations'} onClick={() => openTab('organizations')}>{translate('ui.tenant_organizations')}</button>
      <button type="button" aria-pressed={view === 'audit'} onClick={() => openTab('audit')}>{translate('ui.tenant_administration_audit')}</button>
    </div>
    {view === 'projects' ? <Directory target={tenant + '/projects'} principal={profile.principal} expireSession={expireSession} /> : null}
    {view === 'organizations' ? <TenantOrganizations target={tenant + '/organizations'} expireSession={expireSession} /> : null}
    {view === 'audit' ? <TenantAdministrationAudit target={tenant + '/administration/audit'} expireSession={expireSession} /> : null}
  </>
}

function Directory({ target, principal, expireSession }: { target: string; principal: string; expireSession: () => void }) {
  const [cursor, setCursor] = useState('')
  const [version, setVersion] = useState(0)
  const reload = () => setVersion((current) => current + 1)
  return <>
    <div className="row-actions">
      <button type="button" className="primary" onClick={() => openTenantProjectCreate(target, principal, () => {
        setCursor('')
        reload()
      })}>{translate('ui.create_tenant_project')}</button>
      <button type="button" onClick={reload}>{translate('ui.refresh_list')}</button>
      {cursor ? <button type="button" onClick={() => setCursor('')}>{translate('ui.back_to_first_page')}</button> : null}
    </div>
    <ProjectList key={cursor + '/' + version} target={target} cursor={cursor} expireSession={expireSession} refresh={reload} next={setCursor} />
  </>
}

function ProjectList({ target, cursor, expireSession, refresh, next }: {
  target: string; cursor: string; expireSession: () => void; refresh: () => void; next: (cursor: string) => void
}) {
  const query = cursor ? '?' + new URLSearchParams({ after: cursor }) : ''
  const result = useTenantRead(target + query, readTenantProjects, expireSession)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_page')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { items, next: nextCursor } = result.data
  return <>
    <ConsoleTable columns={[translate('ui.project_id'), translate('ui.project_role'), translate('ui.project_organization'),
      translate('ui.tenant_event_action')]} rows={items.map((project) => ({
      key: project.id,
      cells: [project.role ? <a href={workspaceHref(project.id, 'overview')}>{project.id}</a> : project.id,
        project.role ? roles[project.role] : translate('ui.no_project_membership'),
        project.organization ?? translate('ui.unassigned_organization'),
        <button type="button" onClick={() => openProjectOrganizationForm(target, project, refresh)}>{translate('ui.change_project_organization')}</button>],
    }))} />
    {nextCursor ? <button type="button" onClick={() => next(nextCursor)}>{translate('ui.next_page')}</button> : null}
  </>
}
