import { translate } from '../../../../shared/i18n/runtime'
import { useRef, useState, type FormEvent } from 'react'
import { setDetailNotice } from '../../../../shared/detail/store'
import { useDetailAction } from '../../../../shared/detail/useDetailAction'
import { evidenceSchema, type HostDetail, type VMDetail } from '../../schema'
import { requestRecovery } from './api'
import { observationLabels, observationSchema, observationsFor, type Recovery } from './schema'

type Props = {
  target: string; host: HostDetail; vm: VMDetail; stamp: number; signal: AbortSignal
  cancel: () => void; onSaved: (receipt: Recovery) => void
}

export function RecoveryRequestForm({ target, host, vm, stamp, signal, cancel, onSaved }: Props) {
  const [observation, setObservation] = useState('')
  const attempt = useRef<{ key: string; id: string }>(undefined)
  const { busy, run } = useDetailAction(stamp)

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const fields = new FormData(event.currentTarget)
    const observed = observationSchema.safeParse(observation)
    const first = evidenceSchema.safeParse(fields.get('evidence'))
    if (!observed.success || !observationsFor(vm.state).includes(observed.data) || !first.success || fields.get('verified') !== 'yes') {
      setDetailNotice(stamp, translate('ui.please_check_the_summaries_of_the_evidence_from_the_field_observa'), true)
      return
    }
    let second: string | undefined
    if (observed.data === 'absent') {
      const proof = evidenceSchema.safeParse(fields.get('second'))
      if (!proof.success || proof.data === first.data) {
        setDetailNotice(stamp, translate('ui.two_separate_summaries_of_independent_evidence_are_required_to_co'), true)
        return
      }
      second = proof.data
    }
    const key = JSON.stringify([observed.data, first.data, second])
    if (attempt.current?.key !== key) attempt.current = { key, id: crypto.randomUUID() }
    const { id } = attempt.current
    void run(() => requestRecovery(target, vm.revision, host, id, observed.data, first.data, second, signal), onSaved)
  }

  return <form className="catalog-form" aria-label={translate('ui.recovery_of_evidence_at_the_registration_site')} onSubmit={submit}>
    <fieldset className="detail-form-fields" disabled={busy}>
      <label>{translate('ui.in_situ_observations')}<select required value={observation} onChange={(event) => setObservation(event.target.value)}>
        <option value="">{translate('ui.select_field_observations')}</option>
        {observationsFor(vm.state).map((value) => <option key={value} value={value}>{observationLabels[value]}</option>)}
      </select></label>
      <label>{translate('ui.first_evidence_sha_256')}<input name="evidence" required maxLength={64} pattern="[a-f0-9]{64}" /></label>
      {observation === 'absent' && <label>{translate('ui.second_independent_evidence_sha_256')}<input name="second" required maxLength={64} pattern="[a-f0-9]{64}" /></label>}
      <label><input name="verified" type="checkbox" value="yes" required />{(' ' + translate('ui.i_ve_checked_the_host_s_isolation_the_location_of_the_collection'))}</label>
      <div className="row-actions">
        <button className="primary" type="submit">{translate('ui.submission_of_virtual_machine_restoration_request')}</button>
        <button type="button" onClick={cancel}>{translate('ui.cancel')}</button>
      </div>
    </fieldset>
  </form>
}
