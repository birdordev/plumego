import { translate } from '../../../shared/i18n/runtime'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { providerName } from '../../../shared/display/providers'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import type { ListAssetActions } from '../row-action'
import type { Asset } from '../types'
import { readRetirementPreview } from './retirement-api'

const stoppedStates = new Map([['tencent-cvm', 'stopped'], ['alibaba-ecs', 'stopped'], ['huawei-ecs', 'shutoff']])

export const instanceRetirementActions: ListAssetActions = (asset, { canExecute }) =>
  canExecute && asset.inventory_state === 'observed' && stoppedStates.get(asset.provider) === asset.status.toLowerCase() &&
  asset.ownership_revision > 0
    ? [{ label: translate('ui.application_for_decommissioning'), run: () => showInstanceRetirement(asset) }]
    : []

function showInstanceRetirement(asset: Asset) {
  const base = projectURL() + '/instance-operations'
  openDetail(translate('ui.application_for_decommissioning') + providerName(asset.provider), (stamp, signal) =>
    <RetirementForm asset={asset} base={base} stamp={stamp} signal={signal} />)
}

function RetirementForm({ asset, base, stamp, signal }: { asset: Asset; base: string; stamp: number; signal: AbortSignal }) {
  const query = new URLSearchParams({ account: asset.account, region: asset.region, asset_id: asset.id })
  const preview = useResourceRead(base + '/retirement-preview?' + query, readRetirementPreview, signal)
  if (preview.state === 'loading') return <p role="status">{translate('ui.checking_current_attribution_and_inventory_disk')}</p>
  if (preview.state === 'error') return <p role="alert">{requestErrorMessage(preview.error)}</p>
  const { system_disk_id, ownership_revision } = preview.data

  return <>
    <p>{asset.account} / {asset.region} · {asset.id}</p>
    <p>{(translate('ui.the_instance_and_its_system_disk_will_be_permanently_released_bac') + ' ')}{system_disk_id}{translate('ui.the_application_is_subject_to_independent_approval')}</p>
    <OperationForm stamp={stamp} target={base + '/retire'} revision={ownership_revision} submitLabel={translate('ui.submission_of_a_request_for_decommissioning')}
      payload={(data) => {
        const confirm_asset_id = formText(data, 'confirm_asset_id')
        if (confirm_asset_id !== asset.id) throw new Error(translate('ui.please_enter_the_full_instance_id_to_confirm_retirement'))
        return { account: asset.account, region: asset.region, asset_id: asset.id, system_disk_id, confirm_asset_id }
      }}>
      <label>{translate('ui.confirm_instance_id')}<input name="confirm_asset_id" autoComplete="off" required maxLength={128} /></label>
    </OperationForm>
  </>
}
