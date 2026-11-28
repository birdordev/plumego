import { translate } from '../../../shared/i18n/runtime'
import { ConsoleRequestError } from '../../../shared/api/requests'
import { DetailForm } from '../../../shared/detail/DetailForm'
import { issueServiceCredential, maxCredentialTTL, revokeServiceCredential, serviceCredentialInput, type ServiceCredential } from './api'

export type CredentialAction = { kind: 'issue' } | { kind: 'rotate' | 'revoke'; id: string }

export function ServiceCredentialAction({ target, stamp, signal, action, saved, cancel }: {
  target: string; stamp: number; signal: AbortSignal; action: CredentialAction
  saved: (credential: ServiceCredential) => void; cancel: () => void
}) {
  async function submit(form: FormData) {
    if (action.kind === 'revoke') {
      try {
        return await revokeServiceCredential(target, action.id, signal)
      } catch (error) {
        if (error instanceof ConsoleRequestError && error.status === 409) {
          throw new Error(translate('ui.this_is_the_project_s_last_usable_administrator_credential_rotate'))
        }
        throw error
      }
    }
    const input = serviceCredentialInput.safeParse({
      sha256: form.get('digest'), ttl_seconds: Number(form.get('ttl')), replaces: action.kind === 'rotate' ? action.id : undefined,
    })
    if (!input.success) throw new Error(translate('ui.enter_a_64_character_hexadecimal_digest_and_a_validity_period_bet'))
    return issueServiceCredential(target, input.data, signal)
  }
  const label = { revoke: translate('ui.confirm_revocation'), rotate: translate('ui.confirm_rotation'), issue: translate('ui.confirm_issuance') }[action.kind]
  return <DetailForm stamp={stamp} submitLabel={label} onSubmit={submit} onSaved={saved}>
    {action.kind !== 'issue' ? <p className="hint">{translate('ui.submitting_will_immediately_revoke_credential_0', action.id)}</p> : null}
    {action.kind !== 'revoke' ? <>
      <p className="hint">{translate('ui.generate_a_random_credential_on_the_client_and_enter_its_sha_256')}</p>
      <label>{translate('ui.sha_256_digest')}<input name="digest" maxLength={64} autoComplete="off" required /></label>
      <label>{translate('ui.validity_period_seconds')}<input name="ttl" type="number" step={1} min={60} max={maxCredentialTTL} defaultValue={86400} required /></label>
    </> : null}
    <button type="button" onClick={cancel}>{translate('ui.cancel')}</button>
  </DetailForm>
}
