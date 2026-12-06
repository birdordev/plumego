import { timestamp } from '@/shared/display/time'
import { translate } from '@/shared/i18n/runtime'

type ObservationValue<State extends string> = { status: 'unobserved' } | { status: 'not_applicable' } | { status: 'fresh' | 'stale'; state: State; observed_at: string }

export function Observation<State extends string>({ observation, labels }: { observation?: ObservationValue<State>; labels: Record<State, string> }) {
  if (!observation) return <>—</>
  if (observation.status === 'not_applicable') return <>{translate('ui.bucket_public_access_block_not_applicable')}</>
  if (observation.status === 'unobserved') return <>{translate('ui.not_observed_at_present')}</>
  return <>{labels[observation.state]}<span className="minor">
    {observation.status === 'stale'
      ? translate('ui.governance_stale_observation_timestamp', timestamp(observation.observed_at)) : translate('ui.governance_observed_timestamp', timestamp(observation.observed_at))}
  </span></>
}
