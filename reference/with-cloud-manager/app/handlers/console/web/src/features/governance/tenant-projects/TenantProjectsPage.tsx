import { useState } from 'react'
import type { Profile } from '../../session/store'
import { requestErrorMessage } from '../../../shared/api/requests'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { translate } from '../../../shared/i18n/runtime'
import { workspaceHref } from '../../../shared/navigation/workspace-link'
import { roles } from '../members/roles'
import { readTenantProjects } from './api'
import { openTenantProjectCreate } from './TenantProjectCreate'
import { TenantAdministrationAudit } from './TenantAdministrationAudit'
import { useTenantRead } from './useTenantRead'

export default function TenantProjectsPage({ profile, expireSession }: { profile: Profile; expireSession: () => void }) {
  const [audit, setAudit] = useState(false)
  const tenant = '/v1/tenants/' + encodeURIComponent(profile.tenant)
  return <>
    <div className="view-switcher" role="group" aria-label={translate('ui.tenant_project_management')}>
      <button type="button" aria-pressed={!audit} onClick={() => setAudit(false)}>{translate('ui.tenant_project_directory')}</button>
      <button type="button" aria-pressed={audit} onClick={() => setAudit(true)}>{translate('ui.tenant_administration_audit')}</button>
    </div>
    {audit ? <TenantAdministrationAudit target={tenant + '/administration/audit'} expireSession={expireSession} />
      : <Directory target={tenant + '/projects'} principal={profile.principal} expireSession={expireSession} />}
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
    <ProjectList key={cursor + '/' + version} target={target} cursor={cursor} expireSession={expireSession} next={setCursor} />
  </>
}

function ProjectList({ target, cursor, expireSession, next }: {
  target: string; cursor: string; expireSession: () => void; next: (cursor: string) => void
}) {
  const query = cursor ? '?' + new URLSearchParams({ after: cursor }) : ''
  const result = useTenantRead(target + query, readTenantProjects, expireSession)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_page')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { items, next: nextCursor } = result.data
  return <>
    <ConsoleTable columns={[translate('ui.project_id'), translate('ui.project_role')]} rows={items.map(({ id, role }) => ({
      key: id,
      cells: [role ? <a href={workspaceHref(id, 'overview')}>{id}</a> : id, role ? roles[role] : translate('ui.no_project_membership')],
    }))} />
    {nextCursor ? <button type="button" onClick={() => next(nextCursor)}>{translate('ui.next_page')}</button> : null}
  </>
}
