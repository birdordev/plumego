import { translate } from '../../../shared/i18n/runtime'
import type { FormEvent } from 'react'
import { DetailFields } from '../../../shared/components/DetailFields'
import { setDetailNotice } from '../../../shared/detail/store'
import { useDetailAction } from '../../../shared/detail/useDetailAction'
import { evidenceSchema, siteID, siteIDPattern, type HostDetail } from '../schema'
import { changeHostState, confirmCleanup, type HostAction } from './api'
import type { FenceHistory } from './schema'
import { descriptions, labels } from './state'

export type FenceIntent = { action: HostAction } | { action: 'cleanup'; vm: string; migration: string }

type Props = {
  intent: FenceIntent; history: FenceHistory; target: string; stamp: number; signal: AbortSignal
  cancel: () => void; onSaved: () => void
}

const cleanupInstructions = translate('ui.confirm_that_the_source_domain_and_automatic_startup_configuratio')

function actionFields(intent: FenceIntent, host: HostDetail, events: FenceHistory['events']) {
  if (intent.action === 'cleanup') return <DetailFields fields={[
    [translate('ui.cebu_host'), host.id], [translate('ui.fencing_generation'), host.generation], [translate('ui.virtual_machine'), intent.vm], [translate('ui.evacuate_id'), intent.migration],
  ]} />
  const event = events.find((candidate) => candidate.revision === host.revision)
  return <DetailFields fields={[
    [translate('ui.cebu_host'), host.id], ['UUID', host.uuid], [translate('ui.version_5f76b2bf'), host.revision], [translate('ui.fencing_generation'), host.generation],
    ...(event?.action === 'request-rejoin' ? [
      [translate('ui.applicant'), event.actor], [translate('ui.replace_proxy'), event.replacement_agent], [translate('ui.evidence_of_application_sha_256'), event.evidence_sha256],
    ] as const : []),
  ]} />
}

export function FenceActionForm({ intent, history: { host, events }, target, stamp, signal, cancel, onSaved }: Props) {
  const { busy, run } = useDetailAction(stamp)
  const { action } = intent
  const label = action === 'cleanup' ? translate('ui.confirm_evacuation_source_cleanup') : labels[action]
  const submitLabel = action === 'cleanup' ? translate('ui.submit_evacuation_source_cleanup')
    : action === 'confirm' ? translate('ui.submit_out_of_band_fence_confirmation') : translate('ui.confirm_named_action', label)
  const evidenceRequired = action === 'confirm' || action === 'request-rejoin' || action === 'cleanup'

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const fields = new FormData(event.currentTarget)
    const evidence = evidenceSchema.safeParse(fields.get('evidence'))
    const agent = siteID.safeParse(fields.get('agent'))
    if (evidenceRequired && (!evidence.success || fields.get('verified') !== 'yes')) {
      setDetailNotice(stamp, translate('ui.verify_the_on_site_evidence_and_enter_a_64_character_lowercase_sh'), true)
      return
    }
    if (action === 'request-rejoin' && (!agent.success || agent.data === host.agent)) {
      setDetailNotice(stamp, translate('ui.please_enter_an_id_that_is_different_from_the_current_binding_of'), true)
      return
    }
    if (intent.action === 'cleanup') {
      if (!evidence.success) return
      void run(() => confirmCleanup(target, host.revision, intent.vm, intent.migration, evidence.data, signal), onSaved)
      return
    }
    const hostAction = intent.action
    void run(() => changeHostState(target, host, hostAction, signal, evidence.data, agent.data), onSaved)
  }

  return <form className="catalog-form" aria-label={label} onSubmit={submit}>
    {actionFields(intent, host, events)}
    <p>{action === 'cleanup' ? cleanupInstructions : descriptions[action]}</p>
    <fieldset className="detail-form-fields" disabled={busy}>
      {action === 'request-rejoin' && <label>{translate('ui.replace_proxy_service_provider')}<input name="agent" required maxLength={64} pattern={siteIDPattern} /></label>}
      {evidenceRequired && <>
        <label>{translate('ui.on_site_evidence_sha_256')}<input name="evidence" required maxLength={64} pattern="[a-f0-9]{64}" /></label>
        <label><input name="verified" value="yes" type="checkbox" required />{(' ' + translate('ui.i_ve_checked_the_evidence'))}</label>
      </>}
      <div className="row-actions">
        <button className="primary" type="submit">{submitLabel}</button>
        <button type="button" autoFocus onClick={cancel}>{translate('ui.cancel')}</button>
      </div>
    </fieldset>
  </form>
}
