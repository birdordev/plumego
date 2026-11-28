import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import { InstanceLookup } from '../instances/InstanceLookup'
import type { Asset } from '../types'

type Props = { asset: Asset; address: string; bind: boolean; target: string; stamp: number; signal: AbortSignal }

export function showElasticIPBinding(asset: Asset, bind: boolean) {
  const address = asset.public_addresses?.[0]
  if (!address) return
  const target = projectURL() + '/network-operations/' + (bind ? 'bind-elastic-ip' : 'unbind-elastic-ip')
  openDetail(bind ? translate('ui.application_to_bind_elastic_ip') : translate('ui.application_for_untied_elastic_ip'), (stamp, signal) =>
    <BindingForm asset={asset} address={address} bind={bind} target={target} stamp={stamp} signal={signal} />)
}

function BindingForm({ asset, address, bind, target, stamp, signal }: Props) {
  const [instance, setInstance] = useState<Asset>()
  const requiresPort = asset.provider === 'huawei-ecs'
  return <>
    <p>{asset.account} / {asset.region} · {asset.id} · {address}</p>
    <p className="hint">{bind ? translate('ui.the_binding_sessions_will_configure_the_public_network_addresses') : translate('ui.unbinding_disconnects_this_public_ip_from_the_instance_while_keep')}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={bind ? translate('ui.submission_of_a_binding_application') : translate('ui.submission_of_an_application_for_release')}
      payload={(data) => {
        if (!instance || instance.id !== formText(data, 'instance_id').trim()) throw new Error(translate('ui.please_check_the_instances_first'))
        return { account: asset.account, region: asset.region, asset_id: asset.id, public_address: address,
          instance_id: instance.id, instance_revision: instance.ownership_revision,
          port_id: requiresPort ? formText(data, 'port_id') : undefined }
      }}>
      <InstanceLookup asset={asset} label={bind ? translate('ui.instance_of_target_id') : translate('ui.current_instances_of_binding_id')} stamp={stamp} signal={signal} onVerified={setInstance} />
      {requiresPort ? <label>{translate('ui.netcard_port_id')}<input name="port_id" required maxLength={36} pattern="[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}" /></label> : null}
    </OperationForm>
  </>
}
