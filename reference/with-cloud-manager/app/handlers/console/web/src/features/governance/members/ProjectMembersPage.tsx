import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { readMembers, type ProjectMember } from './api'
import { openMemberEditor } from './ProjectMemberEditor'
import { roles } from './roles'

type Props = { base: string; currentPrincipal: string }

export default function ProjectMembersPage(props: Props) {
  return <MemberWorkspace key={props.base} {...props} />
}

function MemberWorkspace({ base, currentPrincipal }: Props) {
  const [cursor, setCursor] = useState('')
  const [version, setVersion] = useState(0)
  const [notice, setNotice] = useState('')
  const target = base + '/members'
  function reload() {
    setVersion((value) => value + 1)
  }
  function edit(member?: ProjectMember) {
    openMemberEditor(target, currentPrincipal, member, () => {
      if (!member) setCursor('')
      setNotice(translate('ui.project_member_saved'))
      reload()
    })
  }

  return <>
    <div className="row-actions">
      <button type="button" className="primary" onClick={() => edit()}>{translate('ui.grant_project_access')}</button>
      <button type="button" onClick={reload}>{translate('ui.refresh_list')}</button>
      {cursor ? <button type="button" onClick={() => setCursor('')}>{translate('ui.back_to_first_page')}</button> : null}
    </div>
    {notice ? <p role="status" className="notice">{notice}</p> : null}
    <MemberList key={cursor + '/' + version} target={target} cursor={cursor} edit={edit} next={setCursor} />
  </>
}

function MemberList({ target, cursor, edit, next }: {
  target: string; cursor: string; edit: (member: ProjectMember) => void; next: (id: string) => void
}) {
  const query = cursor ? '?' + new URLSearchParams({ after: cursor }) : ''
  const result = useResourceRead(target + query, readMembers)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_project_members')}</p>
  if (result.state === 'error') return <p role="alert" className="notice" data-error="true">{requestErrorMessage(result.error)}</p>
  const { items, next: nextCursor } = result.data
  return <>
    <ConsoleTable columns={[translate('ui.identity'), translate('ui.type'), translate('ui.role'), translate('ui.project_access'), translate('ui.operation')]} rows={items.map((member) => ({
      key: member.principal,
      cells: [member.principal, member.kind === 'human' ? translate('ui.person') : translate('ui.service_accounts'), roles[member.role],
        !member.principal_active ? translate('ui.identity_disabled') : member.active ? translate('ui.enabled_dfb80223') : translate('ui.revoked'),
        <button type="button" onClick={() => edit(member)} aria-label={translate('ui.edit_0', member.principal)}>{translate('ui.edit')}</button>],
    }))} />
    {nextCursor ? <button type="button" onClick={() => next(nextCursor)}>{translate('ui.next_page')}</button> : null}
  </>
}
