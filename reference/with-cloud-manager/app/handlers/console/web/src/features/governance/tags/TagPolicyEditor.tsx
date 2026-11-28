import { translate } from '../../../shared/i18n/runtime'
import { useState, type FormEvent } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '../../../shared/api/requests'
import { tagKinds, tagPolicyInput, type TagPolicy, type TagPolicyInput } from './schema'
import { TagPolicyRuleFields, type RuleDraft } from './TagPolicyRuleFields'

type Props = { policy?: TagPolicy; save: (input: TagPolicyInput) => Promise<void> }

function asDraft(kind: string, keys = ''): RuleDraft {
  return { id: crypto.randomUUID(), kind, keys }
}

export function TagPolicyEditor({ policy, save }: Props) {
  const [maxAge, setMaxAge] = useState(String(policy?.max_age_seconds ?? 3600))
  const [notify, setNotify] = useState(policy?.alert_on_noncompliance ?? false)
  const [rules, setRules] = useState(() => policy?.rules.map((rule) => asDraft(rule.kind, rule.required_keys.join('\n'))) ?? [])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const availableKind = tagKinds.options.find((kind) => rules.every((rule) => rule.kind !== kind))

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy) return
    const input = tagPolicyInput.safeParse({
      max_age_seconds: Number(maxAge),
      alert_on_noncompliance: notify,
      rules: rules.map(({ kind, keys }) => ({ kind, required_keys: keys.split('\n').map((key) => key.trim()).filter(Boolean) })),
    })
    if (!input.success) {
      setError(translate('ui.check_the_validity_period_resource_types_and_tag_keys_each_type_a'))
      return
    }
    setBusy(true)
    setError('')
    try {
      await save(input.data)
    } catch (error) {
      setError(error instanceof ConsoleRequestError && (error.status === 409 || error.status === 412)
        ? translate('ui.label_rules_updated_please_reread_the_rules_and_release_them') : requestErrorMessage(error))
    } finally {
      setBusy(false)
    }
  }

  return <details>
    <summary>{policy ? translate('ui.edit_tab_rules') : translate('ui.create_tab_rules')}</summary>
    <form onSubmit={(event) => void submit(event)} className="filters" aria-busy={busy}>
      <label>{translate('ui.validity_of_evidence_sec')}<input type="number" value={maxAge} min={60} max={604800} required disabled={busy}
          onChange={(event) => setMaxAge(event.target.value)} />
      </label>
      <label><input type="checkbox" checked={notify} disabled={busy}
        onChange={(event) => setNotify(event.target.checked)} />{translate('ui.generate_project_alerts_when_required_tags_are_missing')}</label>
      {rules.map((draft, index) => <TagPolicyRuleFields key={draft.id} index={index} draft={draft} disabled={busy}
        onChange={(next) => setRules((current) => current.map((rule) => rule.id === next.id ? next : rule))}
        onRemove={() => setRules((current) => current.filter((rule) => rule.id !== draft.id))} />)}
      <div className="row-actions">
        <button type="button" disabled={busy || !availableKind}
          onClick={() => availableKind && setRules((current) => [...current, asDraft(availableKind)])}>{translate('ui.add_rules')}</button>
        <button type="submit" className="primary" disabled={busy}>{translate('ui.issuance_rules')}</button>
      </div>
      {rules.length === 0 ? <p className="hint">{translate('ui.the_issuance_of_an_empty_rule_will_discontinue_the_label_complian')}</p> : null}
      {error ? <p role="alert" className="notice" data-error="true">{error}</p> : null}
    </form>
  </details>
}
