import { useState, type FormEvent } from 'react'
import { sessionSnapshot } from '@/features/session/store'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import { readTrafficRules, saveTrafficRule, trafficRuleMetrics, type TrafficRule, type TrafficRuleMetric } from './rules-api'
import './traffic.css'

const titles = {
  client_error_rate: translate('traffic.rule_client_error_rate'),
  server_error_rate: translate('traffic.rule_server_error_rate'),
  slow_request_rate: translate('traffic.rule_slow_request_rate'),
}

const ratio = new Intl.NumberFormat(consoleLocale, { style: 'percent', maximumFractionDigits: 2 })

export function WebsiteTrafficRules({ endpoint, onSaved }: { endpoint: string; onSaved?: () => void }) {
  const [generation, reload] = useState(0)
  return <section>
    <h4>{translate('traffic.rules')}</h4>
    <p>{translate('traffic.rule_help')}</p>
    <button type="button" onClick={() => reload((current) => current + 1)}>{translate('traffic.rule_reload')}</button>
    <RuleList key={generation} target={endpoint + '/rules'} onSaved={onSaved} />
  </section>
}

function RuleList({ target, onSaved }: { target: string; onSaved?: () => void }) {
  const state = useResourceRead(target, readTrafficRules)
  if (state.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (state.state === 'error') return <p role="alert">{requestErrorMessage(state.error)}</p>
  if (sessionSnapshot()?.project.role !== 'admin') return state.data.items.length ?
    <ul>{state.data.items.map((item) => <li key={item.metric}>{translate('traffic.rule_readonly', titles[item.metric],
      ratio.format(item.threshold_bp / 10_000), item.enabled ? translate('traffic.rule_enabled') : translate('traffic.rule_disabled'))}</li>)}</ul> :
    <p>{translate('traffic.rule_none')}</p>
  return <div className="traffic-rule-list">
    {trafficRuleMetrics.map((metric) => <RuleForm key={metric} target={target} metric={metric} onSaved={onSaved}
      existing={state.data.items.find((item) => item.metric === metric)} />)}
  </div>
}

function RuleForm({ target, existing, metric, onSaved }:
  { target: string; existing?: TrafficRule; metric: TrafficRuleMetric; onSaved?: () => void }) {
  const [rule, setRule] = useState(existing)
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending) return
    setError('')
    setSaved(false)
    setPending(true)
    const form = new FormData(event.currentTarget)
    try {
      const committed = await saveTrafficRule(target, metric, rule?.revision ?? 0, {
        enabled: form.has('enabled'), window_minutes: Number(form.get('window')),
        minimum_requests: Number(form.get('minimum')), threshold_bp: Math.round(Number(form.get('threshold')) * 100),
      })
      setRule(committed)
      setSaved(true)
      onSaved?.()
    } catch (reason: unknown) {
      setError(requestErrorMessage(reason))
    } finally {
      setPending(false)
    }
  }
  return <form onSubmit={(event) => { void submit(event) }}>
    <fieldset disabled={pending}>
      <legend>{titles[metric]}</legend>
      <label><input type="checkbox" name="enabled" defaultChecked={existing?.enabled ?? false} />{translate('traffic.rule_enabled')}</label>
      <label>{translate('traffic.rule_threshold')}<input type="number" name="threshold" min="0.01" max="100" step="0.01"
        defaultValue={(existing?.threshold_bp ?? 500) / 100} required /></label>
      <label>{translate('traffic.rule_window')}<input type="number" name="window" min="5" max="60" step="1"
        defaultValue={existing?.window_minutes ?? 10} required /></label>
      <label>{translate('traffic.rule_minimum')}<input type="number" name="minimum" min="1" max="1000000" step="1"
        defaultValue={existing?.minimum_requests ?? 20} required /></label>
      <button type="submit">{translate('traffic.rule_save')}</button>
    </fieldset>
    {error ? <p role="alert">{error}</p> : null}
    {saved ? <p role="status">{translate('traffic.rule_saved')}</p> : null}
  </form>
}
