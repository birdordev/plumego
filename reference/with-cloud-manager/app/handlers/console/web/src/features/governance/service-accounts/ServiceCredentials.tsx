import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { openDetail, setDetailNotice } from '../../../shared/detail/store'
import { timestamp } from '../../../shared/display/time'
import type { ProjectMember } from '../members/api'
import { readServiceCredentials, type ServiceCredential } from './api'
import { ServiceCredentialAction, type CredentialAction } from './ServiceCredentialAction'

type Props = { target: string; stamp: number; signal: AbortSignal; enabled: boolean }
const statusText = { active: translate('ui.active'), expired: translate('ui.expired'), revoked: translate('ui.revoked') }

export function openServiceCredentials(target: string, account: ProjectMember) {
  openDetail(translate('ui.credentials_for_0', account.principal), (stamp, signal) => <CredentialWorkspace
    target={target} stamp={stamp} signal={signal} enabled={account.active && account.principal_active} />)
}

function CredentialWorkspace(props: Props) {
  const [cursor, setCursor] = useState('')
  const [version, setVersion] = useState(0)
  const [action, setAction] = useState<CredentialAction>()
  const refresh = () => setVersion((value) => value + 1)
  function select(next?: CredentialAction) {
    setDetailNotice(props.stamp)
    setAction(next)
  }
  if (action) return <ServiceCredentialAction {...props} action={action} cancel={() => select()} saved={(item) => {
    setAction(undefined)
    if (item.status !== 'revoked') setCursor('')
    refresh()
    setDetailNotice(props.stamp, item.status === 'revoked' ? translate('ui.credential_revoked') : translate('ui.credential_issued'))
  }} />
  return <>
    <div className="row-actions">
      {props.enabled ? <button type="button" className="primary" onClick={() => select({ kind: 'issue' })}>{translate('ui.issue_credential')}</button> : null}
      <button type="button" onClick={refresh}>{translate('ui.refresh_list')}</button>
      {cursor ? <button type="button" onClick={() => setCursor('')}>{translate('ui.back_to_first_page')}</button> : null}
    </div>
    <CredentialList key={cursor + '/' + version} {...props} cursor={cursor} next={setCursor} select={select} />
  </>
}

function CredentialList({ target, cursor, signal, enabled, next, select }: Props & {
  cursor: string; next: (cursor: string) => void; select: (action: CredentialAction) => void
}) {
  const result = useResourceRead(target + (cursor ? '?' + new URLSearchParams({ after: cursor }) : ''), readServiceCredentials, signal)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_credentials')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { items, next: nextCursor } = result.data
  return <>
    <ConsoleTable columns={[translate('ui.credential_id'), translate('ui.status'), translate('ui.expires_at'), translate('ui.operation')]} rows={items.map((item) => ({
      key: item.id, cells: [item.id, statusText[item.status], timestamp(item.expires_at),
        <CredentialButtons item={item} enabled={enabled} select={select} />],
    }))} />
    {nextCursor ? <button type="button" onClick={() => next(nextCursor)}>{translate('ui.next_page')}</button> : null}
  </>
}

function CredentialButtons({ item, enabled, select }: {
  item: ServiceCredential; enabled: boolean; select: (action: CredentialAction) => void
}) {
  if (item.status === 'revoked') return null
  return <div className="row-actions">
    {enabled && item.status === 'active' ? <button type="button" onClick={() => select({ kind: 'rotate', id: item.id })}>{translate('ui.rotate')}</button> : null}
    <button type="button" onClick={() => select({ kind: 'revoke', id: item.id })}>{translate('ui.revoke')}</button>
  </div>
}
