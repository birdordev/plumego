import type { DetailField } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import type { FirewallPlan } from './schema'

export function firewallPlanFields({ target, summary }: FirewallPlan): DetailField[] {
  const fields: DetailField[] = [
    [translate('pod.release_version'), target.version],
    [translate('delivery.lnmp_host'), <code>{summary.host_sha256}</code>],
    [translate('firewall.current_rules'), summary.current_rules],
    [translate('firewall.rollback_window'), translate('firewall.rollback_window_value', summary.rollback_seconds)],
    [translate('firewall.protected_tcp'), summary.protected_tcp.join(', ')],
    [translate('firewall.candidate_rules'), summary.block?.length ? <ul>{summary.block.map(({ source, protocol, port }) =>
      <li key={[source, protocol, port].join(':')}><bdi>{source}</bdi> <code>{protocol.toUpperCase()} {port}</code></li>)}</ul>
      : translate('firewall.empty_block')],
    [translate('firewall.confirmation_label'), translate('firewall.confirmation_help')],
  ]
  if (summary.protected_udp?.length) fields.push([translate('firewall.protected_udp'), summary.protected_udp.join(', ')])
  if (summary.scan_scope && summary.scan_ports) fields.push([
    translate('firewall.scan_scope'), <><bdi>{summary.scan_scope}</bdi> <code>{summary.scan_ports.join(', ')}</code></>,
  ])
  return fields
}
