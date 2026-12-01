import { formatNumber } from '../../../shared/display/number'
import { translate } from '../../../shared/i18n/runtime'
import type { z } from 'zod'
import type { Asset } from '../types'
import { showLoadBalancerBackendDetach, showLoadBalancerBackendWeight } from './members'
import type { configurationSchema, TargetGroup } from './schema'

type Backends = NonNullable<z.infer<typeof configurationSchema>['backends']>
const healthLabels: Partial<Record<string, string>> = {
  healthy: translate('ui.health'), unhealthy: translate('ui.unusual'), initial: translate('ui.initialize'), disabled: translate('ui.disabled_f95ea7f4'), unused: translate('ui.unused'), unknown: translate('ui.unknown'),
}
const roleLabels: Partial<Record<string, string>> = { primary: translate('ui.lord'), secondary: translate('ui.ready') }

function portLabel(port: number) {
  return port === 0 ? translate('ui.dynamic_port') : translate('ui.load_balancer_backend_port', port)
}

export function BackendSections({ asset, backends, groups, editable, classicWeightEditable }:
  { asset: Asset; backends: Backends; groups: TargetGroup[]; editable: boolean; classicWeightEditable: boolean }) {
  const groupsByID = new Map(groups.map((item) => [item.id, item]))
  return <>
    <h3>{translate('ui.back_end_members')}</h3>
    {backends.members.length ? <ul>{backends.members.map((item) => {
      const group = groupsByID.get(item.group_id)
      const modernMemberEditable = editable && item.weight_editable && group?.exclusive
      const weightEditable = modernMemberEditable || (classicWeightEditable && item.weight_editable && group?.kind === 'virtual')
      const port = group?.kind === 'default' && item.port === 0 ? translate('ui.port_is_configured_by_a_listening_device') : portLabel(item.port)
      return <li key={JSON.stringify([item.group_id, item.key, item.port])}>
        {[item.group_id, item.key, roleLabels[item.role ?? ''], port, item.weight === undefined ? '' : translate('ui.load_balancer_backend_weight', formatNumber(item.weight))].filter(Boolean).join(' · ')}
        {weightEditable ? <> <button type="button" onClick={() => showLoadBalancerBackendWeight(asset, item)}>{translate('ui.request_to_modify_weight')}</button></> : null}
        {modernMemberEditable && item.weight === 0 ? <> <button type="button" onClick={() => showLoadBalancerBackendDetach(asset, item)}>{translate('ui.application_for_release_of_a_member')}</button></> : null}
      </li>
    })}</ul> : <p>{translate('ui.no_record')}</p>}
    <h3>{translate('ui.reported_health_checkup')}</h3>
    {backends.checks.length ? <ul>{backends.checks.map((item) =>
      <li key={JSON.stringify([item.listener_id, item.listener_port, item.rule_id, item.group_id, item.key, item.port])}>
        {[item.listener_id, item.listener_port && translate('ui.load_balancer_listener_port', item.listener_port), item.rule_id, item.group_id,
          item.key, portLabel(item.port), healthLabels[item.status] || translate('ui.unknown')].filter(Boolean).join(' · ')}
      </li>,
    )}</ul> : <p>{translate('ui.no_health_results_reported')}</p>}
  </>
}
