import { translate } from '../../shared/i18n/runtime'
import { useState } from 'react'
import { useDetailAction } from '../../shared/detail/useDetailAction'
import { providerOptions } from '../../shared/display/providers'
import { registerAccount } from './api'
import { credentialPattern, credentialRef, identifier, identifierPattern, type Account } from './schema'

export default function CreateAccount({ target, stamp, signal, onSaved }: {
  target: string; stamp: number; signal: AbortSignal; onSaved: (account: Account) => void
}) {
  const [id, setID] = useState('')
  const [provider, setProvider] = useState<string>(providerOptions[0][0])
  const [ref, setRef] = useState('')
  const { busy, run } = useDetailAction(stamp)
  const valid = identifier.safeParse(id).success && credentialRef.safeParse(ref).success
  return <form className="catalog-form" onSubmit={(event) => {
    event.preventDefault()
    if (valid) void run(() => registerAccount(target, { id, provider, credential_ref: ref }, signal), onSaved)
  }}>
    <label>{translate('ui.account_id')}<input value={id} required pattern={identifierPattern} maxLength={128}
      disabled={busy} onChange={(event) => setID(event.target.value)} /></label>
    <label>{translate('ui.cloud_provider')}<select value={provider} disabled={busy} onChange={(event) => setProvider(event.target.value)}>
      {providerOptions.map(([key, name]) => <option key={key} value={key}>{name}</option>)}
    </select></label>
    <label>{translate('ui.credential_reference')}<input type="password" autoComplete="off" value={ref} required pattern={credentialPattern} maxLength={256}
      disabled={busy} onChange={(event) => setRef(event.target.value)} /></label>
    <p>{translate('ui.fill_in_the_documented_references_for_the_managed_end_after_accou')}</p>
    <div className="row-actions"><button className="primary" disabled={!valid || busy}>{translate('ui.confirm_registration')}</button></div>
  </form>
}
