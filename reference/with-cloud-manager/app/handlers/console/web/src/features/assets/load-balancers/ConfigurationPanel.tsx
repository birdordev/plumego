import { translate } from '@/shared/i18n/runtime'
import { formatList } from '@/shared/display/list'
import { ConsoleRequestError, requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { timestamp } from '@/shared/display/time'
import { request } from '@/features/session/client'
import { canExecute } from '@/features/session/project'
import type { Asset } from '../types'
import { showLoadBalancerBackendAttach } from './attach'
import { BackendSections } from './BackendSections'
import { ListenerTLSDetails } from './ListenerTLSDetails'
import { showLoadBalancerRename } from './rename'
import { configurationSchema } from './schema'
import { canEditListenerTLSPolicy, showListenerTLSPolicy } from './tls-policy'
import { TencentTLSBinding } from './TencentTLSBinding'

const groupTypes: Partial<Record<string, string>> = {
  default: translate('ui.default_backend_group'), 'primary-secondary': translate('ui.main_backend_group'), virtual: translate('ui.virtual_server_group'), direct: translate('ui.direct_binding'),
}
const classicListenerProtocols = new Set(['TCP', 'UDP', 'HTTP', 'HTTPS'])

function readConfiguration(target: string, signal: AbortSignal) {
  return request(target, { signal }, configurationSchema)
}

export default function ConfigurationPanel({ target, asset, signal }: { target: string; asset: Asset; signal: AbortSignal }) {
  const result = useResourceRead(target, readConfiguration, signal)
  if (result.state === 'loading') return <p role="status">{translate('ui.reading_last_complete_snapshot')}</p>
  if (result.state === 'error') {
    const error = result.error
    const text = error instanceof ConsoleRequestError && error.status === 404 ? translate('ui.no_configuration_snapshots_are_available_for_the_time_being') : requestErrorMessage(error)
    return <p role="alert" className="notice" data-error="true">{text}</p>
  }

  const configuration = result.data
  const product = asset.load_balancer?.product
  const classic = product === 'alibaba-clb' || (product === 'tencent-clb' &&
    configuration.target_groups.some((group) => group.kind === 'default'))
  const canRequestChanges = asset.ownership_revision > 0 && canExecute()
  const editable = canRequestChanges && !classic

  return <>
    <p>{translate('ui.load_balancer_collection_timestamp', asset.name || asset.id, timestamp(configuration.observed_at))}</p>
    {configuration.tencent_tls_config_id !== undefined ? <TencentTLSBinding asset={asset} configID={configuration.tencent_tls_config_id} editable={editable} /> : null}
    <h3>{translate('ui.listener')}</h3>
    {configuration.listeners.length ? <ul>{configuration.listeners.map((item) => {
      const ports = item.end_port && item.end_port !== item.port ? item.port + '–' + item.end_port : String(item.port)
      const classicRename = product === 'alibaba-clb' && classicListenerProtocols.has(item.protocol) &&
        item.id === asset.id + '.' + item.protocol.toLowerCase() + '.' + item.port
      return <li key={item.id}>
        {[item.name || item.id, item.protocol + ' ' + ports, item.target_group_ids && formatList(item.target_group_ids)].filter(Boolean).join(' · ')}
        {editable || (canRequestChanges && classicRename) ? <> <button type="button" onClick={() => showLoadBalancerRename(asset, item)}>{translate('ui.request_to_change_the_name_of_the_listening_device')}</button></> : null}
        {item.tls ? <ListenerTLSDetails tls={item.tls} /> : null}
        {editable && item.tls?.security_policy && canEditListenerTLSPolicy(product, item.protocol, item.tls.security_policy_editable) ? <button type="button"
          onClick={() => showListenerTLSPolicy(asset, item.id, item.tls?.security_policy ?? '')}>{translate('ui.load_balancer_tls_policy_request')}</button> : null}
      </li>
    })}</ul> : <p>{translate('ui.no_record')}</p>}
    <h3>{translate('ui.backend_group')}</h3>
    {configuration.target_groups.length ? <ul>{configuration.target_groups.map((item) => {
      const classicVirtualGroup = canRequestChanges && product === 'alibaba-clb' && item.kind === 'virtual'
      const groupEditable = classicVirtualGroup || (editable && item.exclusive)
      return <li key={item.id}>
        {[item.name, groupTypes[item.kind ?? ''], item.id, item.protocol, item.algorithm].filter(Boolean).join(' · ')}
        {groupEditable ? <> <button type="button" onClick={() => showLoadBalancerRename(asset, item, true)}>{translate('ui.request_for_a_change_of_name_for_the_backend_group')}</button></> : null}
        {groupEditable && configuration.backends ? <> <button type="button" onClick={() => showLoadBalancerBackendAttach(asset, item)}>{translate('ui.request_to_add_backend')}</button></> : null}
      </li>
    })}</ul> : <p>{translate('ui.no_record')}</p>}
    {configuration.backends ? <BackendSections asset={asset} editable={editable} backends={configuration.backends}
      classicMembersEditable={canRequestChanges && product === 'alibaba-clb'} groups={configuration.target_groups} /> : null}
  </>
}
