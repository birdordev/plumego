import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { submitPlan, type LocalOperation, type LocalPlan } from '../delivery/api'
import { PlanDetails } from '../delivery/PlanDetails'

export function useHostPlan(target: string, saved: (entry: LocalOperation) => void, available: boolean, plans: LocalPlan['plan'][]) {
  const [selection, select] = useState<LocalPlan>()
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const ready = available && selection !== undefined && plans.some((plan) => plan.sha256 === selection.plan.sha256 &&
    plan.source === selection.plan.source && plan.resource === selection.plan.resource)

  async function send() {
    if (!selection || !ready || pending) return
    setError('')
    setPending(true)
    try {
      const entry = await submitPlan(target + '/operations', selection)
      select(undefined)
      saved(entry)
    } catch (reason: unknown) {
      setError(requestErrorMessage(reason))
    } finally {
      setPending(false)
    }
  }

  return {
    choose: (plan: LocalPlan['plan']) => { setError(''); select({ id: crypto.randomUUID(), plan }) },
    pending,
    preview: selection && <section aria-label={translate('delivery.plan_preview')}>
      <PlanDetails id={selection.id} plan={selection.plan} />
      {!ready && <p role="status">{translate('host_process.plan_outdated')}</p>}
      <button type="button" disabled={!ready || pending} onClick={() => { void send() }}>{translate('delivery.submit')}</button>
      {error && <p role="alert">{error}</p>}
    </section>,
  }
}
