import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation, LocalPlan } from '../delivery/api'
import { useHostPlan } from '../host/HostPlanPreview'

export function MySQLCreatePanel({ target, current, plans, saved }: {
  target: string; current: boolean; plans: LocalPlan['plan'][]; saved: (entry: LocalOperation) => void
}) {
  const actions = useHostPlan(target, saved, current, plans)
  return <section>
    <h5>{translate('mysql_inventory.create_database')}</h5>
    <div className="row-actions">{plans.map((plan) =>
      <button type="button" key={plan.sha256} disabled={!current || actions.pending} onClick={() => actions.choose(plan)}>
        {translate('mysql_inventory.create_named', plan.resource)}
      </button>)}</div>
    {actions.preview}
  </section>
}
