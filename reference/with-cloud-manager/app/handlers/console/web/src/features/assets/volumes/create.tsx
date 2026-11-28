import { translate } from '../../../shared/i18n/runtime'
import { z } from 'zod'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'

const storageClasses = new Map<string, readonly string[]>([
  ['tencent-cvm', ['CLOUD_PREMIUM', 'CLOUD_SSD', 'CLOUD_BSSD']],
  ['alibaba-ecs', ['cloud_essd', 'cloud_ssd', 'cloud_efficiency']],
  ['huawei-ecs', ['SAS', 'SSD', 'GPSSD']],
])

const namePattern = '[A-Za-z][A-Za-z0-9_\\-]{1,59}'
const volumeForm = z.object({
  name: z.string().regex(/^[A-Za-z][A-Za-z0-9_-]{1,59}$/),
  disk_type: z.string(),
  size_gib: z.string().regex(/^[0-9]+$/).transform(Number).pipe(z.number().int().min(10).max(32768)),
})

export function supportsVolumeCreation(zone: Asset) {
  const state = zone.status.toLowerCase()
  return zone.inventory_state === 'observed' && (state === 'available' || state === 'observed') &&
    storageClasses.has(zone.provider)
}

export function showVolumeCreation(zone: Asset) {
  const choices = storageClasses.get(zone.provider)
  if (!choices) return
  const target = projectURL() + '/volumes'
  const minimum = zone.provider === 'alibaba-ecs' ? 20 : 10

  openDetail(translate('ui.application_for_an_independent_cloud'), (stamp) => <>
    <p>{zone.account} / {zone.region} · {zone.id}</p>
    <p className="hint">{translate('ui.create_one_pay_as_you_go_data_disk_independent_approval_is_requir')}</p>
    <OperationForm stamp={stamp} target={target} submitLabel={translate('ui.submission_of_a_cloud_application')} payload={(data) => {
      const result = volumeForm.safeParse({
        name: formText(data, 'name'), disk_type: formText(data, 'disk_type'), size_gib: formText(data, 'size_gib'),
      })
      if (!result.success || !choices.includes(result.data.disk_type) || result.data.size_gib < minimum) {
        throw new Error(translate('ui.check_the_name_type_and_capacity_of_the_cloud'))
      }
      return { ...result.data, account: zone.account, region: zone.region, zone: zone.id, encrypted: data.has('encrypted') }
    }}>
      <label>{translate('ui.name')}<input name="name" required maxLength={60} pattern={namePattern} /></label>
      <label>{translate('ui.cloud_disk_type')}<select name="disk_type" defaultValue="" required>
        <option value="">{translate('ui.select_the_cloud_disc_type')}</option>
        {choices.map((choice) => <option key={choice} value={choice}>{choice}</option>)}
      </select></label>
      <label>{translate('ui.capacity_gib')}<input name="size_gib" type="number" min={minimum} max={32768} step={1} required /></label>
      <label><input name="encrypted" type="checkbox" />{(' ' + translate('ui.synchronising_folder'))}</label>
    </OperationForm>
  </>)
}
