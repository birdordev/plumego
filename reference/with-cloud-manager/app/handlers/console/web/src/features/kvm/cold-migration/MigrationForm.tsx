import { translate } from '../../../shared/i18n/runtime'
import { useCallback, useState, type FormEvent } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { DetailFields } from '../../../shared/components/DetailFields'
import { setDetailNotice } from '../../../shared/detail/store'
import { PagedResults } from '../../../shared/collection/PagedResults'
import { SiteImagePicker } from '../detail/SiteImagePicker'
import { listHosts } from '../provisioning/api'
import type { HostOption, Image } from '../provisioning/schema'
import { evidenceSchema } from '../schema'
import { saveAttempt } from './attempt'
import type { Attempt, Eligibility } from './schema'

type Source = Exclude<Eligibility, { mode: 'unavailable' }>
type Props = {
  base: string; site: string; sitePath: string; source: Source; keyName: string; stamp: number; signal: AbortSignal
  back: () => void; prepare: (attempt: Attempt) => void
}

export default function MigrationForm({ base, site, sitePath, source, keyName, stamp, signal, back, prepare }: Props) {
  const { vm } = source
  const [automatic, setAutomatic] = useState(source.mode === 'evacuation')
  const [host, setHost] = useState<HostOption>()
  const [image, setImage] = useState<Image>()
  const read = useCallback((path: string, after: string, requestSignal: AbortSignal) => listHosts(path, after, requestSignal, site), [site])

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const fields = new FormData(event.currentTarget)
    const proof = evidenceSchema.safeParse(fields.get('evidence'))
    if (!proof.success || !image || (!automatic && !host) || fields.get('confirmed') !== 'yes') {
      setDetailNotice(stamp, translate('ui.please_select_the_target_check_the_backup_and_fill_out_the_summar'), true)
      return
    }
    if (image.image_size_bytes > vm.capacity.disk_mib * (1 << 20)) {
      setDetailNotice(stamp, translate('ui.backup_bytes_exceed_the_original_disk_capacity_of_virtual_machine'), true)
      return
    }
    const attempt: Attempt = {
      id: crypto.randomUUID(), source, host: automatic ? undefined : host,
      image: image.image_id, evidence: proof.data, verified: fields.get('verified') === 'yes', started: false,
    }
    try {
      saveAttempt(keyName, attempt)
      prepare(attempt)
    } catch (error) {
      setDetailNotice(stamp, requestErrorMessage(error), true)
    }
  }

  return <form className="catalog-form" onSubmit={submit}>
    <DetailFields fields={[
      [translate('ui.virtual_machine'), vm.id], [translate('ui.host'), vm.host], [translate('ui.source_place_id'), vm.placement_id], [translate('ui.network'), vm.network], [translate('ui.original_ipv4'), vm.ipv4],
      [translate('ui.fencing_generation'), source.mode === 'evacuation' ? source.source_fence_generation : undefined],
    ]} />
    {source.mode === 'evacuation' && <label>{translate('ui.evacuate_site')}<select value={automatic ? 'auto' : 'manual'}
      onChange={(event) => setAutomatic(event.target.value === 'auto')}>
      <option value="auto">{translate('ui.autolocation_in_other_malfunction_areas')}</option><option value="manual">{translate('ui.specify_target_host')}</option>
    </select></label>}
    {!automatic && <section aria-label={translate('ui.target_host')}>
      <h3>{translate('ui.target_host')}</h3>
      {host ? <><p>{host.id} · {host.shared_storage_pool_id ?? host.storage_pool}</p>
        <button type="button" onClick={() => setHost(undefined)}>{translate('ui.target_for_replacement')}</button></>
        : <PagedResults target={base} read={read} signal={signal}>{(items) => {
          const candidates = items.filter((candidate) => candidate.id !== vm.host && candidate.networks.includes(vm.network))
          return candidates.length ? <div className="row-actions">{candidates.map((candidate) =>
            <button type="button" key={candidate.id} onClick={() => setHost(candidate)}>{candidate.id}</button>)}</div>
            : <p role="status">{translate('ui.this_page_is_not_available_with_the_web_candidate_host')}</p>
        }}</PagedResults>}
    </section>}
    <SiteImagePicker sitePath={sitePath} signal={signal} chosen={image} choose={setImage} />
    <label>{translate('ui.on_site_evidence_sha_256')}<input name="evidence" required maxLength={64} pattern="[a-f0-9]{64}" /></label>
    <label><input name="verified" value="yes" type="checkbox" />{(' ' + translate('ui.require_target_to_have_current_valid_backup_checkback'))}</label>
    <label><input name="confirmed" value="yes" type="checkbox" required />{(' ' + translate('ui.i_ve_checked_the_source_status_backup_and_recoverable_time_points'))}</label>
    <div className="row-actions">
      <button type="submit" className="primary">{translate('ui.reconcile_migration_requests')}</button>
      <button type="button" onClick={back}>{translate('ui.return_migration_log')}</button>
    </div>
  </form>
}
