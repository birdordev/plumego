import { useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { billingAlertOptions, projectAlertOptions } from '../labels'
import { alertPolicyID } from '../schema'
import { saveGroup, type NotificationGroup } from './api'

const rules = [...projectAlertOptions, ...billingAlertOptions]

export function AlertGroupForm({ target, existing, onSaved }: {
  target: string
  existing?: NotificationGroup
  onSaved: (item: NotificationGroup) => void
}) {
  const [all, setAll] = useState(existing?.rules.includes('*') ?? false)
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending) return
    setError('')
    const form = new FormData(event.currentTarget)
    const id = alertPolicyID.safeParse(existing?.id ?? form.get('group'))
    const selection = all ? ['*'] : form.getAll('rules').map(String)
    if (!id.success || !selection.length) {
      setError(translate('alert_groups.invalid'))
      return
    }
    setPending(true)
    try {
      onSaved(await saveGroup(target, id.data, existing?.revision ?? 0, form.has('enabled'), selection))
    } catch (reason: unknown) {
      setError(requestErrorMessage(reason))
    } finally {
      setPending(false)
    }
  }

  return <form onSubmit={(event) => { void submit(event) }}>
    <fieldset disabled={pending}>
      <legend>{existing ? existing.id : translate('alert_groups.create')}</legend>
      {!existing ? <label>{translate('alert_groups.name')}
        <input name="group" required maxLength={63} pattern="[a-z0-9][a-z0-9\-]{0,62}" />
      </label> : null}
      <label><input name="enabled" type="checkbox" defaultChecked={existing?.enabled ?? false} />{translate('alert_groups.enabled')}</label>
      <label><input type="checkbox" checked={all} onChange={(event) => setAll(event.target.checked)} />{translate('alert_groups.all_rules')}</label>
      <label>{translate('alert_groups.rules')}
        <select name="rules" multiple size={6} disabled={all} defaultValue={existing?.rules.filter((rule) => rule !== '*')}>
          {rules.map(([rule, label]) => <option key={rule} value={rule}>{label}</option>)}
        </select>
      </label>
      <button type="submit">{translate('alert_groups.save')}</button>
    </fieldset>
    {error ? <p role="alert">{error}</p> : null}
  </form>
}
