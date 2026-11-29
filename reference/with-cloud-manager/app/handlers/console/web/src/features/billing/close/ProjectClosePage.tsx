import { useEffect, useRef, useState, type FormEvent } from 'react'
import { translate } from '../../../shared/i18n/runtime'
import { closeErrorMessage, verifyProjectClose, type CloseScope } from './api'
import { CloseResults } from './CloseResults'
import type { CloseEvidence } from './schema'
import './styles.css'

type Verification = { state: 'idle' | 'loading' } | { state: 'error'; message: string } | { state: 'ready'; evidence: CloseEvidence }

export default function ProjectClosePage(scope: CloseScope) {
  const [result, setResult] = useState<Verification>({ state: 'idle' })
  const active = useRef<AbortController>(null)
  useEffect(() => () => active.current?.abort(), [])

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (active.current) return
    const manifest = new FormData(event.currentTarget).get('manifest')
    if (!(manifest instanceof File) || manifest.size === 0) {
      setResult({ state: 'error', message: translate('ui.billing_close_invalid_manifest') })
      return
    }
    const controller = new AbortController()
    active.current = controller
    setResult({ state: 'loading' })
    try {
      const evidence = await verifyProjectClose(manifest, scope, controller.signal)
      if (!controller.signal.aborted) setResult({ state: 'ready', evidence })
    } catch (error) {
      if (!controller.signal.aborted) setResult({ state: 'error', message: closeErrorMessage(error) })
    } finally {
      active.current = null
    }
  }

  const busy = result.state === 'loading'
  return <section className="collection-page billing-close" aria-labelledby="title" aria-busy={busy}>
    <form className="filters" onSubmit={submit}>
      <label>{translate('ui.billing_close_manifest')}
        <input type="file" name="manifest" accept="application/json,.json" required disabled={busy}
          onChange={() => setResult({ state: 'idle' })} />
      </label>
      <button type="submit" className="primary" disabled={busy}>{translate('ui.billing_close_verify')}</button>
    </form>
    {busy && <p role="status">{translate('ui.billing_close_verifying')}</p>}
    {result.state === 'error' && <p role="alert" className="notice" data-error="true">{result.message}</p>}
    {result.state === 'ready' && <CloseResults evidence={result.evidence} />}
  </section>
}
