import { translate } from '@/shared/i18n/runtime'
import { DetailFields } from '@/shared/components/DetailFields'
import { formText } from '@/shared/detail/form-values'
import { openDetail } from '@/shared/detail/store'
import { OperationForm } from '@/features/operations/forms/OperationForm'
import { projectURL } from '@/features/session/project'
import type { Asset } from '../types'

export function TencentTLSBinding({ asset, configID, editable }: { asset: Asset; configID: string; editable: boolean }) {
  const label = translate('ui.tencent_clb_tls_binding')
  const value = configID || translate('ui.tencent_clb_tls_unbound')
  const action = configID ? translate('ui.tencent_clb_tls_unbind') : translate('ui.tencent_clb_tls_bind')
  return <>
    <DetailFields fields={[[label, value]]} />
    {editable ? <button type="button" onClick={() => showTencentTLSBinding(asset, configID, action)}>{action}</button> : null}
  </>
}

function showTencentTLSBinding(asset: Asset, current: string, title: string) {
  openDetail(title, (stamp) => <>
    <p>{translate('ui.asset_reference_with_revision', asset.account, asset.region, asset.id, asset.ownership_revision)}</p>
    <p>{translate('ui.tencent_clb_tls_scope')}</p>
    {current ? <p>{translate('ui.load_balancer_tls_current_policy_value', current)}</p> : null}
    <OperationForm stamp={stamp} target={projectURL() + '/load-balancers/tls-policy'} revision={asset.ownership_revision} submitLabel={title}
      payload={(data) => {
        const protocols = formText(data, 'protocols').trim()
        const ciphers = formText(data, 'ciphers').trim()
        if (!protocols && !ciphers) throw new Error(translate('ui.tencent_clb_tls_settings_required'))
        return { account: asset.account, region: asset.region, asset_id: asset.id, current_policy: current,
          policy: current ? '' : formText(data, 'policy').trim(), tencent_tls: { protocols, ciphers } }
      }}>
      {!current ? <label>{translate('ui.load_balancer_tls_new_policy')}<input name="policy" required maxLength={128} pattern="pz-[A-Za-z0-9_\-]{1,125}" /></label> : null}
      <label>{translate('ui.tencent_clb_tls_protocols')}<input name="protocols" maxLength={128} /></label>
      <label>{translate('ui.tencent_clb_tls_ciphers')}<input name="ciphers" maxLength={1024} /></label>
    </OperationForm>
  </>)
}
