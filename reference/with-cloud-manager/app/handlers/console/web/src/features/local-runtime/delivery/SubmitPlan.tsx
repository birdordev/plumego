import { useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { parsePlan, submitPlan, type LocalOperation } from './api'
import { PlanDetails } from './PlanDetails'

const maxPlanBytes = 16 * 1024

export function scopedPlan(raw: string, project?: string, kiriAction?: string) {
  if (new TextEncoder().encode(raw).byteLength > maxPlanBytes) return undefined
  const input = parsePlan(raw)
  if (kiriAction && (input?.plan.kind !== 'site-kiri' || input.plan.action !== kiriAction)) return undefined
  if (project && (input?.plan.kind !== 'site-project-release' || input.plan.target !== project)) return undefined
  return input
}

export function SubmitPlan({ target, saved, project, kiriAction }: { kiriAction?: string; target: string; saved: (operation: LocalOperation) => void; project?: string }) {
  const [value, setValue] = useState('')
  const [reading, setReading] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  function parseTargetPlan(raw: string) {
    return scopedPlan(raw, project, kiriAction)
  }

  const plan = parseTargetPlan(value)

  async function loadFile(file: File) {
    setValue('')
    setError('')
    setReading(true)
    try {
      const raw = file.size <= maxPlanBytes ? await file.text() : ''
      if (!parseTargetPlan(raw)) {
        setError(translate('delivery.invalid_plan'))
        return
      }
      setValue(raw)
    } catch {
      setError(translate('delivery.invalid_plan'))
    } finally {
      setReading(false)
    }
  }

  async function send(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!plan || reading || busy) {
      setError(translate('delivery.invalid_plan'))
      return
    }
    setError('')
    setBusy(true)
    try {
      saved(await submitPlan(target, plan))
      setValue('')
    } catch (reason) {
      setError(requestErrorMessage(reason))
    } finally {
      setBusy(false)
    }
  }

  return <form onSubmit={(event) => { void send(event) }}>
    <label>{translate('delivery.import_plan')}
      <input type="file" accept=".json,application/json" disabled={busy || reading} onChange={(event) => {
        const file = event.currentTarget.files?.[0]
        event.currentTarget.value = ''
        if (file) void loadFile(file)
      }} />
    </label>
    <label>{translate('delivery.input_plan')}
      <textarea value={value} onChange={(event) => { setValue(event.target.value); setError('') }} maxLength={maxPlanBytes} rows={5} disabled={busy || reading} />
    </label>
    <p>{translate('delivery.plan_help')}</p>
    {plan && <section aria-label={translate('delivery.plan_preview')}><PlanDetails id={plan.id} plan={plan.plan} /></section>}
    {value && !plan && !error ? <p role="status">{translate('delivery.invalid_plan')}</p> : null}
    <button type="submit" disabled={busy || reading || !plan}>{translate('delivery.submit')}</button>
    {error ? <p role="alert">{error}</p> : null}
  </form>
}
