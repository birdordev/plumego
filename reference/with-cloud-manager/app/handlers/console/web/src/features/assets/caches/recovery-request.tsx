import { translate } from '../../../shared/i18n/runtime'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'

const fields = [
  ['backup_id', translate('ui.backup_id')], ['name', translate('ui.instance_name')], ['vpc_id', translate('ui.cache_recovery_vpc')],
  ['subnet_id', translate('ui.cache_recovery_subnet')], ['security_group_id', translate('ui.cache_recovery_group')], ['zone', translate('ui.availability_zone')],
] as const

export function showCacheRecoveryRequest(asset: Asset) {
  openDetail(translate('ui.cache_recovery_title'), (stamp) => <>
    <p>{translate('ui.asset_reference_with_revision', asset.account, asset.region, asset.id, asset.ownership_revision)}</p>
    <p>{translate('ui.cache_recovery_hint')}</p>
    <OperationForm stamp={stamp} target={projectURL() + '/caches/recover'} revision={asset.ownership_revision}
      submitLabel={translate('ui.cache_recovery_title')} payload={(data) => ({
        account: asset.account, region: asset.region, source_id: asset.id,
        ...Object.fromEntries(fields.map(([name]) => [name, String(data.get(name) ?? '').trim()])),
      })}>
      {fields.map(([name, label]) => <label key={name}>{label}<input name={name} required maxLength={128} /></label>)}
    </OperationForm>
  </>)
}
