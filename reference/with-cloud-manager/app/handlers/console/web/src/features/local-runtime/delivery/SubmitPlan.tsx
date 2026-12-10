import { useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { parsePlan, submitPlan, type LocalOperation } from './api'

export function SubmitPlan({ target, saved }: { target: string; saved: (operation: LocalOperation) => void }) {
  const [value, setValue] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  async function send(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const plan = parsePlan(value)
    if (!plan) {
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
    <label>{translate('delivery.input_plan')}
      <textarea value={value} onChange={(event) => setValue(event.target.value)} maxLength={4096} rows={5} required disabled={busy} />
    </label>
    <p>{translate('delivery.plan_help')}</p>
    <button type="submit" disabled={busy}>{translate('delivery.submit')}</button>
    {error ? <p role="alert">{error}</p> : null}
  </form>
}
