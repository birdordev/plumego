import { formatList } from '@/shared/display/list'
import { formatNumber } from '@/shared/display/number'
import { translate } from '@/shared/i18n/runtime'
import type { NetworkDirection, NetworkPeer, NetworkPort } from './schema'

function portText(port: NetworkPort) {
  if (port.number === undefined && port.name === undefined) return translate('kubernetes.network_policies.protocol_all_ports', port.protocol)
  if (port.end !== undefined && port.number !== undefined) return translate('kubernetes.network_policies.port_range', port.protocol, port.number, port.end)
  return translate('kubernetes.network_policies.port', port.protocol, port.name ?? port.number ?? '')
}

function peerText(peer: NetworkPeer) {
  if ('address_family' in peer) return peer.excluded_cidrs
    ? translate('kubernetes.network_policies.ip_exceptions', peer.address_family, formatNumber(peer.excluded_cidrs))
    : translate('kubernetes.network_policies.ip_block', peer.address_family)
  const scope = peer.namespace_selector === 'local' ? translate('kubernetes.network_policies.local_namespace')
    : peer.namespace_selector === 'all' ? translate('kubernetes.network_policies.all_namespaces')
      : translate('kubernetes.network_policies.filtered_namespaces')
  const pods = peer.pod_selector === 'all' ? translate('kubernetes.network_policies.all_pods') : translate('kubernetes.network_policies.filtered_pods')
  return translate('kubernetes.network_policies.peer_selectors', scope, pods)
}

export function DirectionDetails({ direction }: { direction?: NetworkDirection }) {
  if (!direction) return translate('kubernetes.network_policies.direction_absent')
  if (direction.rules.length === 0) return translate('kubernetes.network_policies.direction_empty')
  return <details>
    <summary>{translate('kubernetes.network_policies.rule_count', formatNumber(direction.rules.length))}</summary>
    <ul>{direction.rules.map((rule, index) => <li key={index}>
      {translate('kubernetes.network_policies.rule_summary',
        rule.peers.length > 0 ? formatList(rule.peers.map(peerText)) : translate('kubernetes.network_policies.all_peers'),
        rule.ports.length > 0 ? formatList(rule.ports.map(portText)) : translate('kubernetes.network_policies.all_ports'))}
    </li>)}</ul>
  </details>
}
