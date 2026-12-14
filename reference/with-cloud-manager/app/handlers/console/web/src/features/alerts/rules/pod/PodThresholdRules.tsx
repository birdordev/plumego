import { useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import { podThresholdConditions, readPodThresholds, savePodThreshold, type PodThresholdCondition, type PodThreshold } from './api'
import { podThresholdLabel } from './labels'

export function PodThresholdRules({ target }: { target: string }) {
  const [generation, reload] = useState(0)
  return <>
    <p>{translate('pod_threshold.evidence')}</p>
    <button type="button" onClick={() => reload((value) => value + 1)}>{translate('traffic.rule_reload')}</button>
    <RuleList key={generation} target={target} />
  </>
}

function RuleList({ target }: { target: string }) {
  const state = useResourceRead(target, readPodThresholds)
  if (state.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (state.state === 'error') return <p role="alert">{requestErrorMessage(state.error)}</p>
  return <div>{podThresholdConditions.map((condition) => <RuleForm key={condition} condition={condition}
    target={target} existing={state.data.items.find((rule) => rule.condition === condition)} />)}</div>
}

function RuleForm({ target, condition, existing }:
  { target: string; condition: PodThresholdCondition; existing?: PodThreshold }) {
  const [rule, setRule] = useState(existing)
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending) return
    const fields = new FormData(event.currentTarget)
    setPending(true)
    setSaved(false)
    setError('')
    try {
      setRule(await savePodThreshold(target, condition, rule?.revision ?? 0, {
        enabled: fields.has('enabled'),
        minimum_pods: Number(fields.get('count')),
        duration_minutes: Number(fields.get('duration')),
      }))
      setSaved(true)
    } catch (reason: unknown) {
      setError(requestErrorMessage(reason))
    } finally {
      setPending(false)
    }
  }
  return <form onSubmit={(event) => { void submit(event) }}>
    <fieldset disabled={pending}>
      <legend>{podThresholdLabel(condition)}</legend>
      <div className="row-actions">
        <label><input type="checkbox" name="enabled" defaultChecked={rule?.enabled ?? false} />{translate('traffic.rule_enabled')}</label>
        <label>{translate('pod_threshold.minimum')}
          <input name="count" type="number" min={1} max={10000} step={1} defaultValue={rule?.minimum_pods ?? 2} required />
        </label>
        <label>{translate('pod_threshold.duration')}
          <input name="duration" type="number" min={1} max={60} step={1} defaultValue={rule?.duration_minutes ?? 5} required />
        </label>
        <button type="submit">{translate('traffic.rule_save')}</button>
      </div>
    </fieldset>
    {error ? <p role="alert">{error}</p> : null}
    {saved ? <p role="status">{translate('traffic.rule_saved')}</p> : null}
  </form>
}
