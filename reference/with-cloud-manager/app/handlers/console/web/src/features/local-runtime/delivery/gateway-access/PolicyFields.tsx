import { translate } from '@/shared/i18n/runtime'
import { ruleLimit, type PolicyDraft, type RuleDraft } from './profile'

type Props = { draft: PolicyDraft; splitTLS: boolean; update: (draft: PolicyDraft) => void }

export function PolicyFields({ draft, splitTLS, update }: Props) {
  function updateRule(index: number, rule: RuleDraft) {
    update({ ...draft, rules: draft.rules.map((current, position) => position === index ? rule : current) })
  }

  function moveRule(index: number, step: number) {
    const rules = [...draft.rules]
    const adjacent = index + step
    if (adjacent < 0 || adjacent >= rules.length) return
    const moved = rules[index]
    rules[index] = rules[adjacent]
    rules[adjacent] = moved
    update({ ...draft, rules })
  }

  return <fieldset>
    <legend>{translate('gateway_access.policy')}</legend>
    {splitTLS ? <p>{translate('gateway_access.split_tls')}</p> : null}
    <label>{translate('gateway_access.allow')}
      <textarea rows={3} maxLength={1056} disabled={splitTLS} value={draft.allow}
        onChange={(event) => update({ ...draft, allow: event.target.value })} />
    </label>
    <label>{translate('gateway_access.deny')}
      <textarea rows={3} maxLength={1056} disabled={splitTLS} value={draft.deny}
        onChange={(event) => update({ ...draft, deny: event.target.value })} />
    </label>
    <label>{translate('gateway_access.paths')}
      <textarea rows={3} maxLength={2080} value={draft.paths}
        onChange={(event) => update({ ...draft, paths: event.target.value })} />
    </label>
    <label><input type="checkbox" checked={draft.log} onChange={(event) => update({ ...draft, log: event.target.checked })} />
      {translate('gateway_access.log')}</label>
    <p>{translate('gateway_access.rule_help')}</p>
    {draft.rules.map((rule, index) => <fieldset key={index}>
      <legend>{translate('gateway_access.rule', String(index + 1))}</legend>
      <label>{translate('gateway_access.rule_id')}
        <input value={rule.id} maxLength={63} onChange={(event) => updateRule(index, { ...rule, id: event.target.value })} />
      </label>
      <label>{translate('gateway_access.rule_path')}
        <input value={rule.path} maxLength={128} onChange={(event) => updateRule(index, { ...rule, path: event.target.value })} />
      </label>
      <label>{translate('gateway_access.rule_methods')}
        <input value={rule.methods} maxLength={136} onChange={(event) => updateRule(index, { ...rule, methods: event.target.value })} />
      </label>
      <label>{translate('gateway_access.rule_headers')}
        <textarea rows={2} value={rule.headers} maxLength={712}
          onChange={(event) => updateRule(index, { ...rule, headers: event.target.value })} />
      </label>
      <label>{translate('gateway_access.rule_query')}
        <textarea rows={2} value={rule.query} maxLength={712}
          onChange={(event) => updateRule(index, { ...rule, query: event.target.value })} />
      </label>
      <label>{translate('gateway_access.rule_body')}
        <input type="text" autoComplete="off" value={rule.body} maxLength={128}
          onChange={(event) => updateRule(index, { ...rule, body: event.target.value })} />
        <small>{translate('gateway_access.rule_body_help')}</small>
      </label>
      <div className="row-actions">
        <button type="button" disabled={index === 0} onClick={() => moveRule(index, -1)}>{translate('gateway_access.move_up')}</button>
        <button type="button" disabled={index + 1 === draft.rules.length} onClick={() => moveRule(index, 1)}>{translate('gateway_access.move_down')}</button>
        <button type="button" onClick={() => update({ ...draft, rules: draft.rules.filter((_, position) => position !== index) })}>
          {translate('gateway_access.remove_rule')}
        </button>
      </div>
    </fieldset>)}
    <button type="button" disabled={draft.rules.length >= ruleLimit} onClick={() => update({
      ...draft, rules: [...draft.rules, { id: '', path: '', methods: '', headers: '', query: '', body: '' }],
    })}>{translate('gateway_access.add_rule')}</button>
  </fieldset>
}
