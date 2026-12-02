import { translate } from '../../../shared/i18n/runtime'
import { useState, type FormEvent } from 'react'
import { DetailFields } from '../../../shared/components/DetailFields'
import { setDetailNotice } from '../../../shared/detail/store'
import { requestErrorMessage } from '../../../shared/api/requests'
import { SiteImagePicker } from '../detail/SiteImagePicker'
import { placementGroup, siteIDPattern } from '../schema'
import { saveDraft } from './draft'
import { PlacementGroupFields } from './PlacementGroupFields'
import { bootVolume, capacityInput, type Draft, type HostOption, type Image } from './schema'

type Props = {
  sitePath: string; host: HostOption; storageKey: string; stamp: number; signal: AbortSignal
  back: () => void; next: (draft: Draft) => void
}

export default function ProvisioningForm({ sitePath, host, storageKey, stamp, signal, back, next }: Props) {
  const [mode, setMode] = useState<'image' | 'volume'>('image')
  const [image, setImage] = useState<Image>()

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const fields = Object.fromEntries(new FormData(event.currentTarget))
    const parsed = capacityInput.safeParse(fields)
    if (!parsed.success || !host.networks.includes(parsed.data.network)) {
      setDetailNotice(stamp, translate('ui.check_the_capacity_network_and_ipv4_address'), true)
      return
    }
    let group: Draft['request']['placement_group']
    if (fields.group_id || fields.group_policy) {
      const selected = placementGroup.safeParse({ id: fields.group_id, policy: fields.group_policy })
      if (!selected.success) {
        setDetailNotice(stamp, translate('ui.kvm_placement_group_invalid'), true)
        return
      }
      group = selected.data
    }
    const volume = bootVolume.safeParse(fields.volume)
    let boot: Draft['boot']
    if (mode === 'image' && image && image.image_size_bytes <= parsed.data.disk_mib * (1 << 20)) {
      boot = { kind: 'image', id: image.image_id }
    } else if (mode === 'volume' && volume.success && !host.shared_storage_pool_id) {
      boot = { kind: 'volume', id: volume.data }
    } else {
      setDetailNotice(stamp, mode === 'image' ? translate('ui.select_the_registration_image_to_overwrite_the_image_bytes_of_dis') : translate('ui.please_fill_in_the_preset_starter_name_if_available'), true)
      return
    }
    const draft: Draft = {
      key: crypto.randomUUID(), site: host.site, attempted: false, boot,
      request: { ...parsed.data, required_host: host.id, storage_pool: host.storage_pool,
        shared_storage_pool_id: host.shared_storage_pool_id, placement_group: group, ttl_seconds: 300 },
    }
    try {
      saveDraft(storageKey, draft)
      next(draft)
    } catch (error) {
      setDetailNotice(stamp, requestErrorMessage(error), true)
    }
  }

  return <form className="catalog-form" onSubmit={submit}>
    <DetailFields fields={[
      [translate('ui.site'), host.site], [translate('ui.cebu_host'), host.id], [translate('ui.storage_pool'), host.storage_pool], [translate('ui.shared_pool'), host.shared_storage_pool_id],
    ]} />
    <label>{translate('ui.network')}<select name="network" required>{host.networks.map((network) => <option key={network}>{network}</option>)}</select></label>
    <label>{translate('ui.virtual_cpu')}<input name="vcpu" type="number" min="1" max="4096" defaultValue="1" required /></label>
    <label>{translate('ui.memory_mib')}<input name="memory_mib" type="number" min="1" max="16777216" defaultValue="1024" required /></label>
    <label>{translate('ui.disk_mib')}<input name="disk_mib" type="number" min="1" max="1099511627776" defaultValue="10240" required /></label>
    <label>{translate('ui.specify_ipv4_optional')}<input name="ipv4" maxLength={15} /></label>
    <PlacementGroupFields />
    {!host.shared_storage_pool_id && <label>{translate('ui.start_source')}<select value={mode} onChange={(event) => setMode(event.target.value === 'volume' ? 'volume' : 'image')}>
      <option value="image">{translate('ui.registered_image')}</option><option value="volume">{translate('ui.special_preset_starter')}</option>
    </select></label>}
    {mode === 'image' ? <SiteImagePicker sitePath={sitePath} signal={signal} chosen={image} choose={setImage} /> :
      <label>{translate('ui.preset_start_paper')}<input name="volume" pattern={siteIDPattern} maxLength={64} required /></label>}
    <div className="row-actions">
      <button type="submit" className="primary">{translate('ui.reconcile_setup_configuration')}</button>
      <button type="button" onClick={back}>{translate('ui.replacement_of_the_host')}</button>
    </div>
  </form>
}
