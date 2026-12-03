import { useRef } from 'react'
import { translate } from '../../../shared/i18n/runtime'
import { maxRemoteProjectBindings, type Binding, type RemoteProjectKind } from './api'

export type BindingDraft = Binding & { id: number }

const identifier = {
  tencent_project: { label: translate('ui.account_binding_tencent_project'), pattern: '(0|[1-9][0-9]{0,18})' },
  alibaba_resource_group: { label: translate('ui.account_binding_alibaba_resource_group'), pattern: 'rg-[a-zA-Z0-9]{1,64}' },
  huawei_iam_project: { label: translate('ui.account_binding_huawei_iam_project'), pattern: '[a-f0-9]{32}' },
} satisfies Record<RemoteProjectKind, { label: string; pattern: string }>

type Props = {
  kind: RemoteProjectKind; drafts: BindingDraft[]; busy: boolean; projectList: string
  onChange: (drafts: BindingDraft[]) => void
}

export function RemoteProjectBindings({ kind, drafts, busy, projectList, onChange }: Props) {
  const nextID = useRef(drafts.length)
  const field = identifier[kind]
  function setValue(id: number, name: keyof Binding, value: string) {
    onChange(drafts.map((draft) => draft.id === id ? { ...draft, [name]: value } : draft))
  }
  return <fieldset disabled={busy}>
    <legend>{translate('ui.account_remote_project_bindings')}</legend>
    <p>{translate('ui.account_remote_project_bindings_description')}</p>
    {drafts.map((draft) => <fieldset key={draft.id}>
      <label>{field.label}<input required maxLength={128} pattern={field.pattern} value={draft.remote_project}
        onChange={(event) => setValue(draft.id, 'remote_project', event.target.value)} /></label>
      <label>{translate('ui.account_tag_assignment_target')}<input required maxLength={256} list={projectList}
        value={draft.target_project} onChange={(event) => setValue(draft.id, 'target_project', event.target.value)} /></label>
      <button type="button" onClick={() => onChange(drafts.filter(({ id }) => id !== draft.id))}>{translate('ui.account_binding_remove')}</button>
    </fieldset>)}
    <button type="button" disabled={drafts.length >= maxRemoteProjectBindings}
      onClick={() => onChange([...drafts, { id: nextID.current++, remote_project: '', target_project: '' }])}>
      {translate('ui.account_binding_add')}
    </button>
  </fieldset>
}
