import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { openMemberEditor } from '../members/ProjectMemberEditor'
import type { ProjectMember } from '../members/api'
import { roles } from '../members/roles'
import { readServiceAccounts } from './api'
import { openServiceAccountCreate } from './ServiceAccountCreate'
import { openServiceCredentials } from './ServiceCredentials'

type Props = { base: string; currentPrincipal: string }

export default function ServiceAccountsPage(props: Props) {
  return <AccountWorkspace key={props.base} {...props} />
}

function AccountWorkspace({ base, currentPrincipal }: Props) {
  const [cursor, setCursor] = useState('')
  const [version, setVersion] = useState(0)
  const target = base + '/service-accounts'
  const refresh = () => setVersion((value) => value + 1)
  return <>
    <div className="row-actions">
      <button type="button" className="primary" onClick={() => openServiceAccountCreate(target, () => {
        setCursor('')
        refresh()
      })}>{translate('ui.register_service_account')}</button>
      <button type="button" onClick={refresh}>{translate('ui.refresh_list')}</button>
      {cursor ? <button type="button" onClick={() => setCursor('')}>{translate('ui.back_to_first_page')}</button> : null}
    </div>
    <AccountList key={cursor + '/' + version} target={target} cursor={cursor} next={setCursor}
      edit={(account) => openMemberEditor(base + '/members', currentPrincipal, account, refresh)} />
  </>
}

function AccountList({ target, cursor, next, edit }: {
  target: string; cursor: string; next: (cursor: string) => void; edit: (account: ProjectMember) => void
}) {
  const result = useResourceRead(target + (cursor ? '?' + new URLSearchParams({ after: cursor }) : ''), readServiceAccounts)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_service_accounts')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { items, next: nextCursor } = result.data
  return <>
    <ConsoleTable columns={[translate('ui.service_accounts'), translate('ui.project_role'), translate('ui.project_access'), translate('ui.operation')]} rows={items.map((account) => ({
      key: account.principal,
      cells: [account.principal, roles[account.role], account.active && account.principal_active ? translate('ui.enabled_dfb80223') : translate('ui.disabled_a8c3698b'),
        <div className="row-actions">
          <button type="button" aria-label={translate('ui.manage_credentials_for_0', account.principal)}
            onClick={() => openServiceCredentials(target + '/' + encodeURIComponent(account.principal) + '/credentials', account)}>{translate('ui.credentials')}</button>
          <button type="button" aria-label={translate('ui.edit_access_for_0', account.principal)} onClick={() => edit(account)}>{translate('ui.permissions')}</button>
        </div>],
    }))} />
    {nextCursor ? <button type="button" onClick={() => next(nextCursor)}>{translate('ui.next_page')}</button> : null}
  </>
}
