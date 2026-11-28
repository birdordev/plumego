import { translate } from '../../../shared/i18n/runtime'
import { useRef, useState, type FormEvent } from 'react'
import { DetailFields } from '../../../shared/components/DetailFields'
import { setDetailNotice } from '../../../shared/detail/store'
import { useDetailAction } from '../../../shared/detail/useDetailAction'
import { evidenceSchema, siteID, siteIDPattern } from '../schema'
import { readBackup, requestCleanup } from './api'
import type { BackupImage, Cleanup, RetainedVolume } from './schema'

type Props = {
  target: string; sitePath: string; volume: RetainedVolume; stamp: number; signal: AbortSignal
  back: () => void; onSaved: (job: Cleanup) => void
}

export default function CleanupRequest({ target, sitePath, volume, stamp, signal, back, onSaved }: Props) {
  const [backup, setBackup] = useState<BackupImage>()
  const attempt = useRef<{ input: string; id: string }>(undefined)
  const { busy, run } = useDetailAction(stamp)

  function lookup(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const id = siteID.safeParse(new FormData(event.currentTarget).get('image'))
    if (!id.success) return
    void run(async () => {
      const image = await readBackup(sitePath, id.data, signal)
      if (image.image_id !== id.data || image.image_size_bytes > volume.max_backup_bytes ||
          (volume.expected_backup_bytes && image.image_size_bytes !== volume.expected_backup_bytes)) {
        throw new Error(translate('ui.the_number_of_bytes_or_identifiers_to_register_back_up_does_not_m'))
      }
      return image
    }, setBackup)
  }

  if (!backup) return <form className="catalog-form" onSubmit={lookup}>
    <fieldset className="detail-form-fields" disabled={busy}>
      <label>{translate('ui.registered_backup_id')}<input name="image" required maxLength={64} pattern={siteIDPattern} /></label>
      <div className="row-actions">
        <button type="submit" className="primary">{translate('ui.check_backup_for_registration')}</button>
        <button type="button" onClick={back}>{translate('ui.back_to_clean_history')}</button>
      </div>
    </fieldset>
  </form>

  function submit(event: FormEvent<HTMLFormElement>, image: BackupImage) {
    event.preventDefault()
    const fields = new FormData(event.currentTarget)
    const proof = evidenceSchema.safeParse(fields.get('proof'))
    if (!proof.success || fields.get('verified') !== 'yes') {
      setDetailNotice(stamp, translate('ui.please_check_back_up_and_retention_policies_and_fill_in_a_summary'), true)
      return
    }
    const input = JSON.stringify([image.image_id, proof.data])
    if (attempt.current?.input !== input) attempt.current = { input, id: crypto.randomUUID() }
    const { id } = attempt.current
    void run(() => requestCleanup(target, volume.host_revision, id, image.image_id, proof.data, signal), onSaved)
  }

  return <form className="catalog-form" onSubmit={(event) => submit(event, backup)}>
    <DetailFields fields={[
      [translate('ui.place_id'), volume.placement_id], [translate('ui.host_at_the_site'), volume.host], [translate('ui.host_version'), volume.host_revision],
      [translate('ui.backup_id'), backup.image_id], [translate('ui.number_of_backup_bytes'), backup.image_size_bytes], [translate('ui.backup_sha_256'), backup.image_sha256],
    ]} />
    <fieldset className="detail-form-fields" disabled={busy}>
      <label>{translate('ui.retain_strategic_evidence_sha_256')}<input name="proof" required maxLength={64} pattern="[a-f0-9]{64}" /></label>
      <label><input name="verified" value="yes" type="checkbox" required />{(' ' + translate('ui.i_ve_checked_the_stand_alone_backup_and_site_retention_strategy'))}</label>
      <div className="row-actions">
        <button type="submit" className="primary">{translate('ui.confirm_the_clean_up_request')}</button>
        <button type="button" onClick={() => { setDetailNotice(stamp); setBackup(undefined) }}>{translate('ui.replace_backup')}</button>
      </div>
    </fieldset>
  </form>
}
