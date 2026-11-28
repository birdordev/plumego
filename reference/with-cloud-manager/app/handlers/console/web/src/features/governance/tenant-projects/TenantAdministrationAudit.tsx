import { useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { timestamp } from '../../../shared/display/time'
import { translate } from '../../../shared/i18n/runtime'
import { readTenantAudit, type TenantAdministrationEvent } from './api'
import { useTenantRead } from './useTenantRead'

const actions: Record<TenantAdministrationEvent['action'], string> = {
  'create-project': translate('ui.create_tenant_project'),
  'set-tenant-administrator': translate('ui.tenant_admin_change'),
  'set-organization': translate('ui.edit_tenant_organization'),
  'assign-project-organization': translate('ui.change_project_organization'),
}

export function TenantAdministrationAudit(props: { target: string; expireSession: () => void }) {
  const [cursor, setCursor] = useState('')
  const [version, setVersion] = useState(0)
  return <>
    <div className="row-actions">
      <button type="button" onClick={() => setVersion((value) => value + 1)}>{translate('ui.refresh_list')}</button>
      {cursor ? <button type="button" onClick={() => setCursor('')}>{translate('ui.back_to_first_page')}</button> : null}
    </div>
    <TenantAuditList key={cursor + '/' + version} {...props} cursor={cursor} next={setCursor} />
  </>
}

function TenantAuditList({ target, expireSession, cursor, next }: {
  target: string; expireSession: () => void; cursor: string; next: (cursor: string) => void
}) {
  const result = useTenantRead(target + (cursor ? '?' + new URLSearchParams({ after: cursor }) : ''), readTenantAudit, expireSession)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_page')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { items, next_after: nextCursor } = result.data
  return <>
    <ConsoleTable columns={[translate('ui.tenant_event_time'), translate('ui.tenant_event_action'), translate('ui.tenant_event_subject'),
      translate('ui.identity'), translate('ui.tenant_event_actor'), translate('ui.status'), translate('ui.project_organization')]} rows={items.map((item) => ({
      key: item.id,
      cells: [timestamp(item.occurred_at), actions[item.action],
        item.subject_id, item.principal, item.actor ?? translate('ui.tenant_install_operator'),
        item.active === undefined ? undefined : item.active ? translate('ui.enabled') : translate('ui.disabled'), organizationDetail(item)],
    }))} />
    {nextCursor ? <button type="button" onClick={() => next(nextCursor)}>{translate('ui.next_page')}</button> : null}
  </>
}

function organizationDetail(item: TenantAdministrationEvent) {
  if (item.action === 'set-organization') {
    return <>{item.organization_name}<br />{item.organization_parent ?? translate('ui.tenant_organization_root')}</>
  }
  if (item.action === 'assign-project-organization') return item.organization ?? translate('ui.unassigned_organization')
  return item.organization
}
