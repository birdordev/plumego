import { translate } from '@/shared/i18n/runtime'
import { readMySQLACLBinding, type LocalOperation, type LocalPlan } from '../delivery/api'
import { mysqlObjectKindLabel, operationActionLabel } from '../delivery/labels'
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
      const resource = binding.object_kind
        ? translate('mysql_inventory.acl_object_scope', mysqlObjectKindLabel(binding.object_kind),
          [binding.database, binding.object, binding.column].filter(Boolean).join('.'))
        : binding.database
      return <button type="button" key={plan.sha256} disabled={!current || actions.pending} onClick={() => actions.choose(plan)}>
        {translate('mysql_inventory.grant_target', operationActionLabel(plan.kind, plan.action),
          binding.privilege, resource, binding.user + '@' + binding.host)}
      </button>
    })}</div>
    {actions.preview}
  </section>
}
