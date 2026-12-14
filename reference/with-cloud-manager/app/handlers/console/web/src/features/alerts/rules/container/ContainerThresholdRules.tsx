import { useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import { ruleSourceLabel } from '../api'
import { deleteContainerThreshold, readContainerThresholds, saveContainerThreshold, type ContainerThresholdRule } from './api'
import { containerThresholdGroupLabel } from './labels'

export function ContainerThresholdRules({ target }: { target: string }) {
  const [generation, reload] = useState(0)
  const [group, select] = useState('_all')
  return <>
    <p>{translate('container_threshold.evidence')}</p>
    <button type="button" onClick={() => reload((value) => value + 1)}>{translate('traffic.rule_reload')}</button>
    <RulePicker key={generation} target={target} group={group} select={select} />
  </>
}

function RulePicker({ target, group, select }: {
  target: string; group: string; select: (value: string) => void
}) {
  const state = useResourceRead(target, readContainerThresholds)
  const [changes, setChanges] = useState(new Map<string, ContainerThresholdRule | null>())
  if (state.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (state.state === 'error') return <p role="alert">{requestErrorMessage(state.error)}</p>
  const current = state.data
  const rules = new Map(current.items.map((item) => [item.group, item]))
  for (const [key, value] of changes) {
    if (value) rules.set(key, value)
    else rules.delete(key)
  }
  const groups = Array.from(new Set(['_all', '_standalone', ...current.projects, ...rules.keys(), group]))
  function selectProject(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const value = String(new FormData(event.currentTarget).get('project') ?? '').trim()
    if (ruleSourceLabel.test(value)) select(value)
  }
  return <>
    <label>{translate('container_threshold.group')}
      <select value={group} onChange={(event) => select(event.target.value)}>
        {groups.map((name) => <option key={name} value={name}>{containerThresholdGroupLabel(name)}</option>)}
      </select>
    </label>
    <form className="row-actions" onSubmit={selectProject}>
      <label>{translate('container_threshold.project')}
        <input name="project" required maxLength={128} pattern="[A-Za-z0-9][A-Za-z0-9_.\-]{0,127}" />
      </label>
      <button type="submit">{translate('container_threshold.select_project')}</button>
    </form>
    <RuleForm key={group} target={target} group={group} current={rules.get(group)}
      update={(value) => setChanges((previous) => new Map(previous).set(group, value))} />
  </>
}

function RuleForm({ target, group, current, update }: {
  target: string; group: string; current?: ContainerThresholdRule; update: (rule: ContainerThresholdRule | null) => void
}) {
  const [pending, setPending] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const [message, setMessage] = useState('')
  const [error, setError] = useState('')

  async function run(change: () => Promise<ContainerThresholdRule | null>, done: string) {
    if (pending) return
    setPending(true)
    setError('')
    setMessage('')
    try {
      update(await change())
      setConfirming(false)
      setMessage(done)
    } catch (reason: unknown) {
      setError(requestErrorMessage(reason))
    } finally {
      setPending(false)
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const fields = new FormData(event.currentTarget)
    void run(() => saveContainerThreshold(target, group, current?.revision ?? '0', {
      enabled: fields.has('enabled'),
      minimum_containers: Number(fields.get('count')),
      duration_minutes: Number(fields.get('duration')),
    }), translate('traffic.rule_saved'))
  }

  return <form onSubmit={submit}>
    <fieldset disabled={pending}>
      <legend>{containerThresholdGroupLabel(group)}</legend>
      <div className="row-actions" key={current ? 'configured' : 'new'}>
        <label><input type="checkbox" name="enabled" defaultChecked={current?.enabled ?? false} />{translate('traffic.rule_enabled')}</label>
        <label>{translate('container_threshold.minimum')}
          <input name="count" type="number" min={1} max={128} step={1} defaultValue={current?.minimum_containers ?? 2} required />
        </label>
        <label>{translate('pod_threshold.duration')}
          <input name="duration" type="number" min={1} max={60} step={1} defaultValue={current?.duration_minutes ?? 5} required />
        </label>
        <button type="submit">{translate('traffic.rule_save')}</button>
        {current && !confirming ? <button type="button" onClick={() => setConfirming(true)}>{translate('container_threshold.remove')}</button> : null}
      </div>
      {current && confirming ? <div>
        <p>{translate('container_threshold.confirm', containerThresholdGroupLabel(group))}</p>
        <button type="button" onClick={() => { void run(async () => {
          await deleteContainerThreshold(target, current)
          return null
        }, translate('container_threshold.removed')) }}>{translate('container_threshold.remove')}</button>
        <button type="button" onClick={() => setConfirming(false)}>{translate('ui.cancel')}</button>
      </div> : null}
    </fieldset>
    {error ? <p role="alert">{error}</p> : null}
    {message ? <p role="status">{message}</p> : null}
  </form>
}
