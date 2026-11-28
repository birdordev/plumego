import { translate } from '../../../shared/i18n/runtime'
import { useState, type FormEvent } from 'react'
import { ConsoleBrand } from '../../../shared/components/ConsoleBrand'
import { LanguageSelect } from '../../../shared/i18n/LanguageSelect'
import { tenantSchema } from '../schema'
import './styles.css'

type Props = {
  hidden: boolean
  restoring: boolean
  notice?: { text: string; error?: boolean }
  onLogin: (tenant: string) => Promise<void>
}

export function LoginPage({ hidden, restoring, notice, onLogin }: Props) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  async function login(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy || restoring) return
    const tenant = tenantSchema.safeParse(new FormData(event.currentTarget).get('tenant'))
    if (!tenant.success) {
      setError(translate('ui.enter_a_valid_tenant_id'))
      return
    }
    setError('')
    setBusy(true)
    try {
      await onLogin(tenant.data)
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : translate('ui.sign_in_failed'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <main id="entry" className="entry" hidden={hidden}>
      <form id="login" onSubmit={login} className="login" aria-labelledby="login-title" aria-busy={restoring || busy}>
        <div className="login-heading">
          <ConsoleBrand />
          <h1 id="login-title">{translate('ui.sign_in_to_the_project_console')}</h1>
          <LanguageSelect />
        </div>
        <label>{translate('ui.tenant_id')}<input id="tenant" name="tenant" required maxLength={256} autoComplete="organization"
          disabled={restoring || busy} aria-describedby="login-message" /></label>
        <button className="primary" disabled={restoring || busy}>
          {restoring ? translate('ui.checking_your_session') : busy ? translate('ui.signing_in') : translate('ui.sign_in_with_your_organization')}
        </button>
        <p id="login-message" className="notice" role="status" data-error={Boolean(error || notice?.error)}>
          {error || notice?.text}
        </p>
        <noscript>{translate('ui.please_enable_javascript_to_login_after')}</noscript>
      </form>
    </main>
  )
}
