import { translate } from '@/shared/i18n/runtime'
import { readMySQLACLBinding, type LocalOperation, type LocalPlan } from '../delivery/api'
import { operationActionLabel } from '../delivery/labels'
import { useHostPlan } from '../host/HostPlanPreview'

export function MySQLACLPanel({ target, current, plans, saved }: {
  target: string; current: boolean; plans: LocalPlan['plan'][]; saved: (entry: LocalOperation) => void
}) {
  const actions = useHostPlan(target, saved, current, plans)
  return <section>
    <h5>{translate('mysql_inventory.manage_grants')}</h5>
    <div className="row-actions">{plans.map((plan) => {
      const binding = readMySQLACLBinding(plan.manifest)
      if (!binding) return null
      return <button type="button" key={plan.sha256} disabled={!current || actions.pending} onClick={() => actions.choose(plan)}>
        {translate('mysql_inventory.grant_target', operationActionLabel(plan.kind, plan.action),
          binding.privilege, binding.database, binding.user + '@' + binding.host)}
      </button>
    })}</div>
    {actions.preview}
  </section>
}
