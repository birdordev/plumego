import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { ConsoleRequestError } from '../../../shared/api/requests'
import { DetailFields } from '../../../shared/components/DetailFields'
import { useDetailAction } from '../../../shared/detail/useDetailAction'
import { submitEvacuation } from './api'
import { clearDraft, saveDraft } from './draft'
import { MemberFields } from './MemberFields'
import type { Draft } from './schema'

export default function EvacuationSubmission({ target, keyName, draft, stamp, signal, back, onSaved }: {
  target: string; keyName: string; draft: Draft; stamp: number; signal: AbortSignal
  back: () => void; onSaved: (id: string) => void
}) {
  const [phase, setPhase] = useState(draft.phase)
  const { busy, run } = useDetailAction(stamp)
  function confirm() {
    void run(async () => {
      saveDraft(keyName, { ...draft, phase: 'sent' })
      setPhase('sent')
      try {
        const id = await submitEvacuation(target, draft, signal)
        if (id !== draft.id) throw new Error(translate('ui.the_service_returns_a_reply_id_that_does_not_correspond_to_the_or'))
        clearDraft(keyName, draft.id)
        return id
      } catch (error) {
        if (error instanceof ConsoleRequestError && [400, 409, 412, 413, 415].includes(error.status)) {
          saveDraft(keyName, { ...draft, phase: 'rejected' })
          setPhase('rejected')
        }
        throw error
      }
    }, onSaved)
  }
  return <>
    <DetailFields fields={[
      [translate('ui.application_id'), draft.id], [translate('ui.host_version_of_source'), draft.host_revision], [translate('ui.target_fencing_generation'), draft.source_fence_generation],
      [translate('ui.target_placement'), translate('ui.autolocation_in_other_malfunction_areas')],
    ]} />
    <ol className="evacuation-list">{draft.items.map((item) => <li key={item.vm_id}><MemberFields member={item} /></li>)}</ol>
    <p>{draft.mode === 'plan' ? translate('ui.the_controller_will_not_generate_batches_until_the_independent_ap')
      : translate('ui.destination_capacity_for_all_members_is_reserved_in_one_transacti')}</p>
    {phase === 'sent' && !busy && <p role="status">{translate('ui.submission_of_results_to_be_confirmed_retry_will_follow_the_origi')}</p>}
    {phase === 'rejected' && <p role="status">{translate('ui.service_has_been_denied_you_can_drop_the_draft_and_re_choice_it')}</p>}
    <div className="row-actions">
      {phase !== 'rejected' && <button type="button" disabled={busy} className="primary" onClick={confirm}>
        {phase === 'sent' ? translate('ui.retesting_application') : draft.mode === 'plan' ? translate('ui.confirm_the_evacuation_plan') : translate('ui.confirming_evacuation_request')}
      </button>}
      <button type="button" disabled={busy} onClick={back}>{translate('ui.return_to_evacuation_desk')}</button>
      {phase !== 'sent' && <button type="button" disabled={busy} onClick={() => void run(async () => {
        clearDraft(keyName, draft.id)
      }, back)}>{translate('ui.discard_draft_evacuation')}</button>}
    </div>
  </>
}
