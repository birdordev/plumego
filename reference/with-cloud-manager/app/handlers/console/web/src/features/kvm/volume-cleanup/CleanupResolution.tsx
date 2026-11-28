import { translate } from '../../../shared/i18n/runtime'
import { useState, type FormEvent } from 'react'
import { setDetailNotice } from '../../../shared/detail/store'
import { useDetailAction } from '../../../shared/detail/useDetailAction'
import { evidenceSchema } from '../schema'
import { resolveCleanup } from './api'
import type { Cleanup } from './schema'

type Props = {
  target: string; job: Cleanup; stamp: number; signal: AbortSignal
  cancel: () => void; onSaved: (job: Cleanup) => void
}

export function CleanupResolution({ target, job, stamp, signal, cancel, onSaved }: Props) {
  const [observed, setObserved] = useState('')
  const { busy, run } = useDetailAction(stamp)

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const fields = new FormData(event.currentTarget)
    const first = evidenceSchema.safeParse(fields.get('evidence'))
    if ((observed !== 'present' && observed !== 'absent') || !first.success || fields.get('verified') !== 'yes') {
      setDetailNotice(stamp, translate('ui.please_check_the_physical_status_of_the_live_evidence_and_select'), true)
      return
    }
    let second: string | undefined
    if (observed === 'absent') {
      const proof = evidenceSchema.safeParse(fields.get('second'))
      if (!proof.success || proof.data === first.data) {
        setDetailNotice(stamp, translate('ui.the_absence_of_the_confirmation_volume_requires_two_separate_summ'), true)
        return
      }
      second = proof.data
    }
    const proof = { observed, evidence_sha256: first.data, second_evidence_sha256: second } as const
    void run(() => resolveCleanup(target, job.revision, proof, signal), onSaved)
  }

  return <form className="catalog-form" aria-label={translate('ui.based_on_evidence_from_the_scene')} onSubmit={submit}>
    <p>{translate('ui.please_check_on_site_that_the_fencing_of_the_host_and_the_old_rem')}</p>
    <fieldset className="detail-form-fields" disabled={busy}>
      <label>{translate('ui.volume_status')}<select required value={observed} onChange={(event) => setObserved(event.target.value)}>
        <option value="">{translate('ui.select_field_status')}</option>
        <option value="present">{translate('ui.volkswagen_still_in_place_reserved_for_occupation')}</option>
        <option value="absent">{translate('ui.volume_is_missing_return_retention_capacity')}</option>
      </select></label>
      <label>{translate('ui.on_site_evidence_sha_256')}<input name="evidence" required maxLength={64} pattern="[a-f0-9]{64}" /></label>
      {observed === 'absent' && <label>{translate('ui.second_independent_evidence_sha_256')}<input name="second" required maxLength={64} pattern="[a-f0-9]{64}" /></label>}
      <label><input type="checkbox" name="verified" value="yes" required />{(' ' + translate('ui.i_ve_checked_the_evidence_of_the_quarantine_the_process_and_the_f'))}</label>
      <div className="row-actions">
        <button type="submit" className="primary">{translate('ui.confirm_settlement_cleanup')}</button>
        <button type="button" onClick={cancel}>{translate('ui.cancel')}</button>
      </div>
    </fieldset>
  </form>
}
