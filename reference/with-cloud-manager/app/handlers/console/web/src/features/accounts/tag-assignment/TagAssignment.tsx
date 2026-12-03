import { useId, useRef, useState, type FormEvent } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { useDetailAction } from '../../../shared/detail/useDetailAction'
import { setDetailNotice } from '../../../shared/detail/store'
import { translate } from '../../../shared/i18n/runtime'
import { maxTagAssignmentRules, readTagAssignment, replaceTagAssignment, tagAssignmentRule, type Policy, type Rule } from './api'
import { RemoteProjectBindings, type BindingDraft } from './RemoteProjectBindings'

type Props = { target: string; signal: AbortSignal; stamp: number; projects: string[]; back: () => void }
type Draft = { id: number; rule: Rule }

export function TagAssignment(props: Props) {
  const [load, setLoad] = useState(0)
  const reload = () => setLoad((current) => current + 1)
  return <section aria-labelledby="tag-assignment-heading">
    <h3 id="tag-assignment-heading">{translate('ui.account_tag_assignment')}</h3>
    <p>{translate('ui.account_tag_assignment_description')}</p>
    <AssignmentContent key={load} {...props} reload={reload} />
  </section>
}

function AssignmentContent(props: Props & { reload: () => void }) {
  const result = useResourceRead(props.target, readTagAssignment, props.signal)
  if (result.state === 'ready') return <AssignmentEditor {...props} initial={result.data} />
  return <>
    {result.state === 'loading'
      ? <p role="status">{translate('ui.loading_21bd738e')}</p>
      : <p role="alert">{requestErrorMessage(result.error)}</p>}
    <div className="row-actions">
      <button type="button" onClick={props.back}>{translate('ui.return_cloud_account')}</button>
      {result.state === 'error' && <button type="button" onClick={props.reload}>{translate('ui.reread_policy')}</button>}
    </div>
  </>
}

function AssignmentEditor({ initial, target, signal, stamp, projects, back, reload }: Props & { initial: Policy; reload: () => void }) {
  const nextID = useRef(initial.rules.length)
  const [drafts, setDrafts] = useState<Draft[]>(() => initial.rules.map((rule, id) => ({ rule, id })))
  const [bindings, setBindings] = useState<BindingDraft[]>(() => initial.remote_project_bindings.map((binding, id) => ({ ...binding, id })))
  const projectList = useId()
  const { busy, run } = useDetailAction(stamp)

  function update(id: number, field: keyof Rule, value: string) {
    setDrafts((items) => items.map((draft) => draft.id === id ? { ...draft, rule: { ...draft.rule, [field]: value } } : draft))
  }

  function add() {
    const id = nextID.current++
    setDrafts((items) => [...items, { id, rule: { key: '', value: '', target_project: '' } }])
  }

  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const rules = drafts.map(({ rule }) => rule)
    const unique = new Set(rules.map(({ key, value }) => JSON.stringify([key, value])))
    if (rules.length > maxTagAssignmentRules || unique.size !== rules.length || rules.some((rule) => !tagAssignmentRule.safeParse(rule).success)) {
      setDetailNotice(stamp, translate('ui.account_tag_assignment_invalid'), true)
      return
    }
    const remoteBindings = bindings.map(({ remote_project, target_project }) => ({ remote_project, target_project }))
    if (new Set(remoteBindings.map(({ remote_project }) => remote_project)).size !== remoteBindings.length) {
      setDetailNotice(stamp, translate('ui.account_binding_duplicate'), true)
      return
    }
    void run(() => replaceTagAssignment(target, initial, rules, remoteBindings, signal), () => {
      setDetailNotice(stamp, translate('ui.account_tag_assignment_saved'))
      reload()
    })
  }

  return <form className="catalog-form" onSubmit={save} aria-busy={busy}>
    <p>{translate('ui.account_tag_assignment_revision', initial.revision)}</p>
    <datalist id={projectList}>{projects.map((project) => <option key={project} value={project} />)}</datalist>
    {initial.remote_project_kind && <RemoteProjectBindings kind={initial.remote_project_kind} drafts={bindings} busy={busy}
      projectList={projectList} onChange={setBindings} />}
    {drafts.map(({ id, rule }, index) => <fieldset className="detail-form-fields" key={id} disabled={busy}>
      <legend>{translate('ui.account_tag_assignment_rule', index + 1)}</legend>
      <label>{translate('ui.account_tag_assignment_key')}<input required maxLength={128} value={rule.key}
        onChange={(event) => update(id, 'key', event.target.value)} /></label>
      <label>{translate('ui.account_tag_assignment_value')}<input maxLength={256} value={rule.value}
        onChange={(event) => update(id, 'value', event.target.value)} /></label>
      <label>{translate('ui.account_tag_assignment_target')}<input required maxLength={256} list={projectList}
        value={rule.target_project} onChange={(event) => update(id, 'target_project', event.target.value)} /></label>
      <button type="button" onClick={() => setDrafts((items) => items.filter((item) => item.id !== id))}>{translate('ui.account_tag_assignment_remove')}</button>
    </fieldset>)}
    <div className="row-actions">
      <button type="button" onClick={back} disabled={busy}>{translate('ui.return_cloud_account')}</button>
      <button type="button" disabled={busy} onClick={() => { setDetailNotice(stamp); reload() }}>{translate('ui.reread_policy')}</button>
      <button type="button" disabled={busy || drafts.length >= maxTagAssignmentRules} onClick={add}>{translate('ui.account_tag_assignment_add')}</button>
      <button type="submit" className="primary" disabled={busy}>{translate('ui.account_tag_assignment_save')}</button>
    </div>
  </form>
}
