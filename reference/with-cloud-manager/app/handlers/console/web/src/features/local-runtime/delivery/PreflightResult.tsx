import { translate } from '@/shared/i18n/runtime'
import { dateText } from '../format'
import { PlanDetails } from './PlanDetails'
import type { useConnectorPreflight } from './useConnectorPreflight'

type Props = {
  flow: ReturnType<typeof useConnectorPreflight>
  labels: { waiting: string; ineligible: string; unavailable: string }
}

export function PreflightResult({ flow, labels }: Props) {
  const { state, waiting, running, error, stale, unconfirmed, reset, submit } = flow
  return <>
    {waiting && !error ? <p role="status">{labels.waiting}</p> : null}
    {state?.status === 'ineligible' ? <p role="alert">{labels.ineligible}</p> : null}
    {state?.status === 'unavailable' ? <p role="alert">{labels.unavailable}</p> : null}
    {error ? <p role="alert">{error}</p> : null}
    {error && waiting ? <button type="button" onClick={reset}>{translate('delivery.preflight_reset')}</button> : null}
    {stale && !unconfirmed && !running && (state?.plan || state?.status === 'pending' || state?.status === 'claimed')
      ? <p role="alert">{translate('delivery.preflight_expired')}</p> : null}
    {state?.plan && (!stale || unconfirmed || running) ? <section aria-label={translate('delivery.plan_preview')}>
      <p>{translate('delivery.preflight_expires', dateText(state.expires_at))}</p>
      <PlanDetails plan={state.plan} id={state.id} />
      {unconfirmed && <p role="status">{translate('delivery.preflight_unconfirmed', state.id)}</p>}
      <button type="button" disabled={running} onClick={() => { void submit() }}>
        {unconfirmed ? translate('delivery.preflight_reconcile') : translate('delivery.submit')}
      </button>
    </section> : null}
  </>
}
