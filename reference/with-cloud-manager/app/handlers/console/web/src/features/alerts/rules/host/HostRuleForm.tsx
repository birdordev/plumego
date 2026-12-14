import { useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { saveHostRule, type HostMetric, type HostRule } from './api'

export function HostRuleForm({ target, resource, metric, definition, existing, onSaved }:
  { target: string; resource: string; metric: HostMetric; definition: { name: string; max: number; initial: number; unit: string }; existing?: HostRule; onSaved: (rule: HostRule) => void }) {
  const [rule, setRule] = useState(existing)
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)
  const previousHost = rule && rule.resource !== resource
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending) return
    setError('')
    setSaved(false)
    setPending(true)
    const values = new FormData(event.currentTarget)
    try {
      const updated = await saveHostRule(target, metric, rule?.revision ?? 0, {
        resource, enabled: values.has('enabled'), window_minutes: Number(values.get('window')),
        threshold: Number(values.get('threshold')),
      })
      setRule(updated)
      setSaved(true)
      onSaved(updated)
    } catch (reason: unknown) {
      setError(requestErrorMessage(reason))
    } finally {
      setPending(false)
    }
  }
  return <form onSubmit={(event) => { void submit(event) }}>
    <fieldset disabled={pending}>
      <legend>{definition.name}</legend>
      {previousHost ? <p>{translate('host_threshold.previous_host', rule.resource)}</p> : null}
      <div className="row-actions">
        <label><input type="checkbox" name="enabled" defaultChecked={!previousHost && (rule?.enabled ?? false)} />{translate('traffic.rule_enabled')}</label>
        <label>{definition.unit}<input name="threshold" type="number" min={1} max={definition.max} step={1}
          defaultValue={previousHost ? definition.initial : (rule?.threshold ?? definition.initial)} required /></label>
        <label>{translate('traffic.rule_window')}<input name="window" type="number" min={2} max={15} step={1}
          defaultValue={previousHost ? 5 : (rule?.window_minutes ?? 5)} required /></label>
        <button type="submit">{translate('traffic.rule_save')}</button>
      </div>
    </fieldset>
    {error ? <p role="alert">{error}</p> : null}
    {saved ? <p role="status">{translate('traffic.rule_saved')}</p> : null}
  </form>
}
