import { useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { billingAlertOptions, projectAlertOptions } from '../labels'
import { alertPolicyID } from '../schema'
import { scheduleMaintenance } from './api'

const rules = [...projectAlertOptions, ...billingAlertOptions]

export function MaintenanceForm({ target, onSaved }: { target: string; onSaved: () => void }) {
  const [all, setAll] = useState(false)
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending) return
    setError('')
    const form = new FormData(event.currentTarget)
    const id = alertPolicyID.safeParse(form.get('id'))
    const starts = new Date(String(form.get('starts')))
    const ends = new Date(String(form.get('ends')))
    const selection = all ? ['*'] : form.getAll('rules').map(String)
    if (!id.success || !Number.isFinite(starts.getTime()) || !Number.isFinite(ends.getTime()) || ends <= starts || !selection.length) {
      setError(translate('alert_maintenance.invalid'))
      return
    }
    setPending(true)
    try {
      await scheduleMaintenance(target, id.data, starts.toISOString(), ends.toISOString(), selection)
      onSaved()
    } catch (reason: unknown) {
      setError(requestErrorMessage(reason))
    } finally {
      setPending(false)
    }
  }

  return <form onSubmit={(event) => { void submit(event) }}>
    <fieldset disabled={pending}>
      <legend>{translate('alert_maintenance.schedule')}</legend>
      <label>{translate('alert_maintenance.name')}
        <input name="id" required maxLength={63} pattern="[a-z0-9][a-z0-9\-]{0,62}" />
      </label>
      <label>{translate('alert_maintenance.starts')}<input type="datetime-local" name="starts" required /></label>
      <label>{translate('alert_maintenance.ends')}<input type="datetime-local" name="ends" required /></label>
      <small>{translate('alert_maintenance.local_time', Intl.DateTimeFormat().resolvedOptions().timeZone)}</small>
      <label><input type="checkbox" checked={all} onChange={(event) => setAll(event.target.checked)} />{translate('alert_groups.all_rules')}</label>
      <label>{translate('alert_maintenance.rules')}
        <select name="rules" multiple size={6} disabled={all}>
          {rules.map(([rule, label]) => <option key={rule} value={rule}>{label}</option>)}
        </select>
      </label>
      <button type="submit">{translate('alert_maintenance.schedule')}</button>
    </fieldset>
    {error ? <p role="alert">{error}</p> : null}
  </form>
}
