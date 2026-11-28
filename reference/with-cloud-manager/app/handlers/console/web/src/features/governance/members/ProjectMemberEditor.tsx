import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { SelectField } from '../../../shared/components/SelectField'
import { DetailForm } from '../../../shared/detail/DetailForm'
import { closeDetail, openDetail } from '../../../shared/detail/store'
import { memberRole, principalID, readMember, saveMember, type ProjectMember } from './api'
import { roleOptions } from './roles'

type EditorProps = {
  target: string
  currentPrincipal: string
  stamp: number
  signal: AbortSignal
  saved: () => void
}

export function openMemberEditor(target: string, currentPrincipal: string, member: ProjectMember | undefined, saved: () => void) {
  openDetail(member ? translate('ui.edit_project_member') : translate('ui.grant_project_access'), (stamp, signal) => {
    const props = { target, currentPrincipal, stamp, signal, saved }
    return member ? <ReadMember {...props} principal={member.principal} /> : <MemberEditor {...props} />
  })
}

function ReadMember(props: EditorProps & { principal: string }) {
  const [version, setVersion] = useState(0)
  return <MemberDetail key={version} {...props} reload={() => setVersion((value) => value + 1)} />
}

function MemberDetail(props: EditorProps & { principal: string; reload: () => void }) {
  const result = useResourceRead(props.target + '/' + encodeURIComponent(props.principal), readMember, props.signal)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_member_permissions')}</p>
  return <>
    {result.state === 'error'
      ? <p role="alert">{requestErrorMessage(result.error)}</p>
      : <MemberEditor {...props} initial={result.data} />}
    <button type="button" onClick={props.reload}>{translate('ui.reload_member')}</button>
  </>
}

function MemberEditor({ target, currentPrincipal, stamp, signal, saved, initial }: EditorProps & { initial?: ProjectMember }) {
  async function submit(form: FormData) {
    const principal = principalID.safeParse(initial?.principal ?? String(form.get('principal') ?? '').trim())
    const role = memberRole.safeParse(form.get('role'))
    if (!principal.success || !role.success) throw new Error(translate('ui.enter_a_valid_id_and_select_the_project_role'))
    const active = !initial || form.has('active')
    try {
      return await saveMember(target + '/' + encodeURIComponent(principal.data), initial?.revision ?? '0', { role: role.data, active }, signal)
    } catch (error) {
      if (error instanceof ConsoleRequestError && error.status === 412) {
        throw new Error(initial ? translate('ui.the_member_has_changed_reload_it_before_saving') : translate('ui.this_identity_is_already_a_project_member_refresh_the_list_and_ed'))
      }
      if (error instanceof ConsoleRequestError && error.status === 409) {
        throw new Error(translate('ui.the_project_must_retain_an_active_administrator_only_active_ident'))
      }
      if (error instanceof ConsoleRequestError && error.status === 404) {
        throw new Error(translate('ui.this_identity_or_member_was_not_found_in_the_current_tenant'))
      }
      throw error
    }
  }

  return <DetailForm stamp={stamp} submitLabel={translate('ui.save_member_permissions')} onSubmit={submit} onSaved={(member) => {
    if (member.principal === currentPrincipal && initial?.revision !== member.revision) {
      window.location.reload()
      return
    }
    closeDetail()
    saved()
  }}>
    {initial
      ? <p>{(translate('ui.identity') + ' ')}{initial.principal}{(' ' + translate('ui.version') + ' ')}{initial.revision}</p>
      : <label>{translate('ui.registered_identity_id')}<input name="principal" maxLength={256} required /></label>}
    <SelectField label={translate('ui.project_role')} name="role" options={roleOptions} initialValue={initial?.role} />
    {initial ? <label><input type="checkbox" name="active" defaultChecked={initial.active} />{translate('ui.allow_access_to_this_project')}</label> : null}
  </DetailForm>
}
