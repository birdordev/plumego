import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import { InstanceLookup } from '../instances/InstanceLookup'
import type { Asset } from '../types'
import type { TargetGroup } from './schema'

type Props = { asset: Asset; group: TargetGroup; target: string; stamp: number; signal: AbortSignal }

export function showLoadBalancerBackendAttach(asset: Asset, group: TargetGroup) {
  const target = projectURL() + '/load-balancers/attach-backend'
  openDetail(translate('ui.application_to_add_a_backend_member'), (stamp, signal) =>
    <AttachForm asset={asset} group={group} target={target} stamp={stamp} signal={signal} />)
}

function AttachForm({ asset, group, target, stamp, signal }: Props) {
  const [instance, setInstance] = useState<Asset>()
  return <>
    <p>{asset.account} / {asset.region} · {asset.id} · {group.name || group.id}</p>
    <p className="hint">{translate('ui.new_members_are_admitted_with_zero_weights_and_applications_are_s')}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.submission_of_a_binding_application')}
      payload={(data) => {
        if (!instance || instance.id !== formText(data, 'instance_id').trim()) throw new Error(translate('ui.please_check_the_instances_first'))
        return { account: asset.account, region: asset.region, asset_id: asset.id, target_group_id: group.id,
          instance_id: instance.id, instance_revision: instance.ownership_revision, port: Number(data.get('port')) }
      }}>
      <InstanceLookup asset={asset} label={translate('ui.backend_instance_id')} stamp={stamp} signal={signal} onVerified={setInstance} />
      <label>{translate('ui.backend')}<input name="port" type="number" min={1} max={65535} step={1} required /></label>
    </OperationForm>
  </>
}
