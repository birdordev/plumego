import { translate } from '@/shared/i18n/runtime'
import { formText } from '@/shared/detail/form-values'
import { openDetail } from '@/shared/detail/store'
import { OperationForm } from '@/features/operations/forms/OperationForm'
import { projectURL } from '@/features/session/project'
import type { Asset } from '../types'

const supportedProtocols = new Map([['alibaba-alb', 'HTTPS'], ['alibaba-nlb', 'TCPSSL']])

export function canEditListenerTLSPolicy(product: string | undefined, protocol: string, available?: boolean) {
  if (product === 'huawei-elb') return available === true && protocol === 'HTTPS'
  return product !== undefined && supportedProtocols.get(product) === protocol
}

export function showListenerTLSPolicy(asset: Asset, listenerID: string, currentPolicy: string) {
  const title = translate('ui.load_balancer_tls_policy_request')
  openDetail(title, (stamp) => <>
    <p>{translate('ui.asset_reference_with_revision', asset.account, asset.region, asset.id, asset.ownership_revision)}</p>
    <p>{translate('ui.load_balancer_component_reference', translate('ui.listener'), listenerID)}</p>
    <p>{translate('ui.load_balancer_tls_current_policy_value', currentPolicy)}</p>
    <OperationForm stamp={stamp} target={projectURL() + '/load-balancers/tls-policy'} revision={asset.ownership_revision} submitLabel={title}
      payload={(data) => {
        const policy = formText(data, 'policy')
        if (policy === currentPolicy) throw new Error(translate('ui.load_balancer_tls_policy_differs'))
        return { account: asset.account, region: asset.region, asset_id: asset.id, listener_id: listenerID, current_policy: currentPolicy, policy }
      }}>
      <label>{translate('ui.load_balancer_tls_new_policy')}<input name="policy" required maxLength={128} pattern="[A-Za-z0-9_.\-]{1,128}" /></label>
    </OperationForm>
  </>)
}
