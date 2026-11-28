import { useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { translate } from '../../../shared/i18n/runtime'
import { readOrganizations } from './organization-api'
import { openOrganizationForm } from './TenantOrganizationForm'
import { useTenantRead } from './useTenantRead'

export function TenantOrganizations({ target, expireSession }: { target: string; expireSession: () => void }) {
  const [cursor, setCursor] = useState('')
  const [version, setVersion] = useState(0)
  const refresh = () => setVersion((current) => current + 1)
  return <>
    <div className="row-actions">
      <button type="button" className="primary" onClick={() => openOrganizationForm(target, undefined, () => {
        setCursor('')
        refresh()
      })}>{translate('ui.create_tenant_organization')}</button>
      <button type="button" onClick={refresh}>{translate('ui.refresh_list')}</button>
      {cursor ? <button type="button" onClick={() => setCursor('')}>{translate('ui.back_to_first_page')}</button> : null}
    </div>
    <OrganizationList key={cursor + '/' + version} target={target} cursor={cursor}
      expireSession={expireSession} refresh={refresh} next={setCursor} />
  </>
}

function OrganizationList({ target, cursor, expireSession, refresh, next }: {
  target: string; cursor: string; expireSession: () => void; refresh: () => void; next: (cursor: string) => void
}) {
  const query = cursor ? '?' + new URLSearchParams({ after: cursor }) : ''
  const result = useTenantRead(target + query, readOrganizations, expireSession)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_page')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { items, next: nextCursor } = result.data
  return <>
    <ConsoleTable columns={[
      translate('ui.organization_id'), translate('ui.organization_name'), translate('ui.parent_organization'),
      translate('ui.status'), translate('ui.tenant_event_action'),
    ]} rows={items.map((unit) => ({
      key: unit.id,
      cells: [unit.id, unit.name, unit.parent ?? translate('ui.tenant_organization_root'),
        unit.active ? translate('ui.enabled') : translate('ui.archived_tenant_organization'),
        <button type="button" onClick={() => openOrganizationForm(target, unit, refresh)}>{translate('ui.edit_tenant_organization')}</button>],
    }))} />
    {nextCursor ? <button type="button" onClick={() => next(nextCursor)}>{translate('ui.next_page')}</button> : null}
  </>
}
