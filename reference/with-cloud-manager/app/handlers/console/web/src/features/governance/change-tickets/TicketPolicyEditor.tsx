import { translate } from '../../../shared/i18n/runtime'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '../../../shared/api/requests'
import { saveTicketPolicy } from './api'
import { policyInput, type TicketPolicy } from './schema'

type Props = { target: string; initial?: TicketPolicy; reload: () => void }

export function TicketPolicyEditor({ target, initial, reload }: Props) {
  const [policy, setPolicy] = useState(initial)
  const [busy, setBusy] = useState(false)
  const [notice, setNotice] = useState<{ text: string; error?: boolean }>()
  const pending = useRef<AbortController>(null)
  useEffect(() => () => pending.current?.abort(), [])

  async function publish(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending.current) return
    const form = new FormData(event.currentTarget)
    const actions = String(form.get('actions') ?? '').split(/\s*,\s*|\s+/).filter(Boolean)
    const input = policyInput.safeParse({ actions, verifier: String(form.get('verifier') ?? '').trim() })
    if (!input.success || (!policy && !actions.length)) {
      setNotice({ text: translate('ui.enter_the_verifier_principal_and_valid_actions_use_on_its_own_for'), error: true })
      return
    }
    const controller = new AbortController()
    pending.current = controller
    setBusy(true)
    setNotice(undefined)
    try {
      const saved = await saveTicketPolicy(target, input.data, policy?.revision, controller.signal)
      if (!controller.signal.aborted) {
        setPolicy(saved)
        setNotice({ text: translate('ui.a_worksheet_strategy_has_been_published') })
      }
    } catch (error) {
      if (!controller.signal.aborted) {
        const conflict = error instanceof ConsoleRequestError && (error.status === 409 || error.status === 412)
        setNotice({ text: conflict ? translate('ui.policy_version_changed_please_check_the_draft_and_reread_it_and_r') : requestErrorMessage(error), error: true })
      }
    } finally {
      pending.current = null
      if (!controller.signal.aborted) setBusy(false)
    }
  }

  return <form className="filters" aria-busy={busy} onSubmit={(event) => void publish(event)}>
    <p className="hint">{policy ? translate('ui.current_revision_0_1', policy.revision, policy.actions.length ? translate('ui.enabled_dfb80223') : translate('ui.disabled_a8c3698b')) : translate('ui.the_project_has_yet_to_issue_a_worksheet_strategy')}</p>
    <label>{translate('ui.verification_services')}<input name="verifier" defaultValue={policy?.verifier} maxLength={128} disabled={busy} /></label>
    <label>{translate('ui.actions_requiring_worksheets')}<textarea name="actions" rows={5} defaultValue={policy?.actions.join('\n')} maxLength={16384} disabled={busy} />
    </label>
    <p className="hint">{translate('ui.enter_one_action_per_line_or_enter_on_its_own_to_cover_all_action')}</p>
    <div className="row-actions">
      <button type="submit" className="primary" disabled={busy}>{translate('ui.release_worksheet_policy')}</button>
      <button type="button" disabled={busy} onClick={reload}>{translate('ui.reread_policy')}</button>
    </div>
    {notice ? <p role={notice.error ? 'alert' : 'status'} className="notice" data-error={Boolean(notice.error)}>{notice.text}</p> : null}
  </form>
}
