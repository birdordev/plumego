import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import type { ListAssetActions } from '../row-action'
import type { Asset } from '../types'
import { readInstanceResizeOptions } from './resize-options'

const stoppedStates = new Map([['tencent-cvm', 'STOPPED'], ['alibaba-ecs', 'Stopped'], ['huawei-ecs', 'SHUTOFF']])

export const instanceResizeActions: ListAssetActions = (asset, { canExecute }) =>
  canExecute && asset.inventory_state === 'observed' && asset.ownership_revision > 0 &&
    asset.instance_type && stoppedStates.get(asset.provider) === asset.status
    ? [{ label: translate('ui.request_for_change_of_specifications'), run: () => showInstanceResize(asset) }] : []

function showInstanceResize(asset: Asset) {
  const base = projectURL() + '/instances'
  openDetail(translate('ui.request_for_a_change_in_specifications_for_the_instance'), (stamp, signal) => <ResizeOptionsPanel asset={asset} base={base} stamp={stamp} signal={signal} />)
}

type Props = { asset: Asset; base: string; stamp: number; signal: AbortSignal }

function ResizeOptionsPanel(props: Props) {
  const [requestNumber, setRequestNumber] = useState(0)
  return <ResizeOptionsResult key={requestNumber} {...props} refresh={() => setRequestNumber((number) => number + 1)} />
}

function ResizeOptionsResult({ asset, base, stamp, signal, refresh }: Props & { refresh: () => void }) {
  const query = new URLSearchParams({ account: asset.account, region: asset.region, asset_id: asset.id })
  const result = useResourceRead(base + '/resize-options?' + query, readInstanceResizeOptions, signal)
  if (result.state === 'loading') return <p role="status">{translate('ui.querying_vendor_variable_specifications')}</p>
  const retry = <button type="button" onClick={refresh}>{translate('ui.re_query')}</button>
  if (result.state === 'error') return <><p role="alert">{requestErrorMessage(result.error)}</p>{retry}</>
  const options = result.data
  if (options.current_type !== asset.instance_type || options.ownership_revision !== asset.ownership_revision) {
    return <p role="alert">{translate('ui.for_instance_the_specification_or_attribution_has_changed_please')}</p>
  }
  if (options.state === 'pending') return <><p role="status">{translate('ui.the_controller_is_still_searching_for_manufacturer_specifications')}</p>{retry}</>
  if (options.state === 'unavailable') return <><p role="status">{translate('ui.no_valid_manufacturer_specifications_have_been_obtained_and_pleas')}</p>{retry}</>
  if (!options.target_types.length) return <><p>{translate('ui.currently_there_are_no_applicable_target_specifications')}</p>{retry}</>
  const autoStart = asset.provider === 'tencent-cvm'
  return <>
    <p>{asset.account} / {asset.region} · {asset.id} · {options.zone}</p>
    <p>{(translate('ui.current_specification') + ' ')}{options.current_type}{(' ' + translate('ui.need_for_independent_approval'))}</p>
    <OperationForm stamp={stamp} target={base + '/resize'} revision={options.ownership_revision} submitLabel={translate('ui.submission_of_request_for_change_of_specifications')}
      payload={(data) => {
        const target = formText(data, 'target_type')
        if (!target || !options.target_types.includes(target)) throw new Error(translate('ui.select_the_vendor_specifications_that_you_can_apply_for'))
        if (!options.expires_at || Date.parse(options.expires_at) <= Date.now()) throw new Error(translate('ui.the_specifications_of_the_manufacturer_have_expired_and_should_be'))
        if (autoStart && !data.has('accept_auto_start')) throw new Error(translate('ui.please_confirm_that_the_instance_will_be_activated_after_the_chan'))
        return { account: asset.account, region: asset.region, asset_id: asset.id, current_type: options.current_type,
          target_type: target, accept_auto_start: autoStart }
      }}>
      <label>{translate('ui.objective_specification')}<select name="target_type" defaultValue="" required>
        <option value="" disabled>{translate('ui.please_select_the_specification')}</option>
        {options.target_types.map((type) => <option key={type} value={type}>{type}</option>)}
      </select></label>
      {autoStart ? <label><input name="accept_auto_start" type="checkbox" required />{translate('ui.we_agreed_to_start_the_case_after_the_change_of_the_cloud_was_com')}</label> : null}
      {asset.provider === 'alibaba-ecs' ? <p className="hint">{translate('ui.alibaba_cloud_instances_must_use_standard_shutdown_mode_the_new_s')}</p> : null}
    </OperationForm>
    {retry}
  </>
}
