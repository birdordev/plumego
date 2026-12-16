import { operationActionLabel } from '../delivery/labels'
import { translate } from '@/shared/i18n/runtime'
import { readPostgresDatabaseACLBinding, type LocalOperation, type LocalPlan } from '../delivery/api'
import { useHostPlan } from '../host/HostPlanPreview'

export function PostgresRolePlanPanel({ target, current, plans, memberships, databaseACL, saved }: {
  target: string; current: boolean; plans: LocalPlan['plan'][]; memberships: LocalPlan['plan'][]
  databaseACL: LocalPlan['plan'][]; saved: (operation: LocalOperation) => void
}) {
  const actions = useHostPlan(target, saved, current, [...plans, ...memberships, ...databaseACL])
  return <section>
    {plans.length ? <>
      <h5>{translate('postgres_access.create_group_role')}</h5>
      <p>{translate('postgres_access.group_role_scope')}</p>
      <div className="row-actions">{plans.map((plan) => <button type="button" key={plan.sha256}
        disabled={!current || actions.pending} onClick={() => actions.choose(plan)}>{plan.resource}</button>)}</div>
    </> : null}
    {memberships.length ? <>
      <h5>{translate('postgres_access.manage_memberships')}</h5>
      <p>{translate('postgres_access.membership_policy')}</p>
      <div className="row-actions">{memberships.map((plan) => <button type="button" key={plan.sha256}
        disabled={!current || actions.pending} onClick={() => actions.choose(plan)}>{translate('postgres_access.membership_action_target',
          operationActionLabel(plan.kind, plan.action), plan.resource, plan.source)}</button>)}</div>
    </> : null}
    {databaseACL.length ? <>
      <h5>{translate('postgres_access.manage_database_acl')}</h5>
      <p>{translate('postgres_access.database_acl_policy')}</p>
      <div className="row-actions">{databaseACL.map((plan) => {
        const binding = readPostgresDatabaseACLBinding(plan.manifest)
        const targetName = [plan.resource, binding?.schema, binding?.object].filter(Boolean).join(' / ')
        return <button type="button" key={plan.sha256} disabled={!current || actions.pending} onClick={() => actions.choose(plan)}>
          {translate('postgres_access.database_acl_action_target', operationActionLabel(plan.kind, plan.action), binding?.privilege, targetName, plan.source)}
        </button>
      })}</div>
    </> : null}
    {actions.preview}
  </section>
}
