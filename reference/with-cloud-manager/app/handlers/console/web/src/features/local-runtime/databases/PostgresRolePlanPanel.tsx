import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation, LocalPlan } from '../delivery/api'
import { useHostPlan } from '../host/HostPlanPreview'

export function PostgresRolePlanPanel({ target, current, plans, saved }: {
  target: string; current: boolean; plans: LocalPlan['plan'][]; saved: (operation: LocalOperation) => void
}) {
  const actions = useHostPlan(target, saved, current, plans)
  return <section>
    <h5>{translate('postgres_access.create_group_role')}</h5>
    <p>{translate('postgres_access.group_role_scope')}</p>
    <div className="row-actions">{plans.map((plan) => <button type="button" key={plan.sha256}
      disabled={!current || actions.pending} onClick={() => actions.choose(plan)}>{plan.resource}</button>)}</div>
    {actions.preview}
  </section>
}
