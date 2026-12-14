import { useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import { detailMetrics, metrics, readHostDetailRules, readHostRules, saveHostRule, type HostMetric, type HostRule } from './api'
import { hostThresholdMetrics } from './labels'

type RuleListProps = { target: string; resource: string; onSaved: () => void }

export function HostThresholdRules({ target, resource, onSaved, details }: RuleListProps & { details: boolean }) {
  const [generation, reload] = useState(0)
  return <section>
    <h4>{resource}</h4>
    <p>{translate('host_threshold.evidence')}</p>
    <button type="button" onClick={() => reload((value) => value + 1)}>{translate('traffic.rule_reload')}</button>
    <HostRuleList key={generation} target={target} resource={resource} onSaved={onSaved} detailed={false} />
    {details ? <HostRuleList key={'detail-' + generation} target={target} resource={resource} onSaved={onSaved} detailed /> : null}
  </section>
}

function HostRuleList({ target, resource, onSaved, detailed }: RuleListProps & { detailed: boolean }) {
  const state = useResourceRead<{ items: HostRule[] }>(target, detailed ? readHostDetailRules : readHostRules)
  if (state.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (state.state === 'error') return <p role="alert">{requestErrorMessage(state.error)}</p>
  return <div>
    {(detailed ? detailMetrics : metrics).map((metric) => <HostRuleForm key={metric} target={target} resource={resource} metric={metric}
      existing={state.data.items.find((item) => item.metric === metric)} onSaved={onSaved} />)}
  </div>
}

function HostRuleForm({ target, resource, metric, existing, onSaved }:
  { target: string; resource: string; metric: HostMetric; existing?: HostRule; onSaved: () => void }) {
  const [rule, setRule] = useState(existing)
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)
  const previousHost = rule && rule.resource !== resource
  const definition = hostThresholdMetrics[metric]
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending) return
    setError('')
    setSaved(false)
    setPending(true)
    const values = new FormData(event.currentTarget)
    try {
      setRule(await saveHostRule(target, metric, rule?.revision ?? 0, {
        resource, enabled: values.has('enabled'), window_minutes: Number(values.get('window')),
        threshold: Number(values.get('threshold')),
      }))
      setSaved(true)
      onSaved()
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
        <label>{translate('host_threshold.value')}<input name="threshold" type="number" min={1} max={definition.max} step={1}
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
