import { formatNumber } from '../../../../shared/display/number'
import { translate } from '../../../../shared/i18n/runtime'
import type { Autoscaler, DisruptionBudget } from './schema'

const selectorLabels = {
  none: translate('kubernetes.workload_policies.selector_none'),
  all: translate('kubernetes.workload_policies.selector_all'),
  filtered: translate('kubernetes.workload_policies.selector_filtered'),
}

const evictionLabels = {
  IfHealthyBudget: translate('kubernetes.workload_policies.healthy_budget'),
  AlwaysAllow: translate('kubernetes.workload_policies.always_allow'),
}

export function AutoscalerDetails({ autoscaler }: { autoscaler: Autoscaler }) {
  return <dl>
    <dt>{translate('kubernetes.workload_policies.target')}</dt>
    <dd>{[autoscaler.target_api_version, autoscaler.target_kind, autoscaler.target_name].filter(Boolean).join(' · ')}</dd>
    <dt>{translate('kubernetes.workload_policies.min_replicas')}</dt>
    <dd>{formatNumber(autoscaler.min_replicas)}</dd>
    <dt>{translate('kubernetes.workload_policies.max_replicas')}</dt>
    <dd>{formatNumber(autoscaler.max_replicas)}</dd>
    <dt>{translate('kubernetes.workload_policies.current_replicas')}</dt>
    <dd>{autoscaler.current_replicas === undefined ? translate('ui.unknown') : formatNumber(autoscaler.current_replicas)}</dd>
    <dt>{translate('kubernetes.workload_policies.desired_replicas')}</dt>
    <dd>{autoscaler.desired_replicas === undefined ? translate('ui.unknown') : formatNumber(autoscaler.desired_replicas)}</dd>
  </dl>
}

export function BudgetDetails({ budget }: { budget: DisruptionBudget }) {
  return <dl>
    <dt>{translate('kubernetes.workload_policies.selector')}</dt>
    <dd>{selectorLabels[budget.selector]}</dd>
    {budget.min_available !== undefined && <>
      <dt>{translate('kubernetes.workload_policies.min_available')}</dt>
      <dd>{budget.min_available}</dd>
    </>}
    {budget.max_unavailable !== undefined && <>
      <dt>{translate('kubernetes.workload_policies.max_unavailable')}</dt>
      <dd>{budget.max_unavailable}</dd>
    </>}
    <dt>{translate('kubernetes.workload_policies.unhealthy_eviction')}</dt>
    <dd>{evictionLabels[budget.unhealthy_eviction_policy]}</dd>
    {budget.status && <>
      <dt>{translate('kubernetes.workload_policies.allowed')}</dt>
      <dd>{formatNumber(budget.status.allowed)}</dd>
      <dt>{translate('kubernetes.workload_policies.current_healthy')}</dt>
      <dd>{formatNumber(budget.status.current_healthy)}</dd>
      <dt>{translate('kubernetes.workload_policies.desired_healthy')}</dt>
      <dd>{formatNumber(budget.status.desired_healthy)}</dd>
      <dt>{translate('kubernetes.workload_policies.expected_pods')}</dt>
      <dd>{formatNumber(budget.status.expected_pods)}</dd>
    </>}
  </dl>
}
