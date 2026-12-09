import { type FormEvent } from 'react'
import { closeDetail, openDetail } from '@/shared/detail/store'
import { useDetailAction } from '@/shared/detail/useDetailAction'
import { translate } from '@/shared/i18n/runtime'
import { bindScope, type Scope } from './api'

export function showScopeBinding(path: string, connector: string, onBound: (scope: Scope) => void) {
  openDetail(translate('pod.bind_scope'), (stamp, signal) => <ScopeBinding path={path} connector={connector}
    stamp={stamp} signal={signal} onBound={onBound} />)
}

function ScopeBinding({ path, connector, stamp, signal, onBound }: {
  path: string; connector: string; stamp: number; signal: AbortSignal; onBound: (scope: Scope) => void
}) {
  const { busy, run } = useDetailAction(stamp)
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    const value = (name: string) => String(form.get(name) ?? '').trim()
    void run(() => bindScope(path, { cluster: value('cluster'), namespace: value('namespace'),
      site: value('site'), connector: value('connector') }, signal), (scope) => {
      onBound(scope)
      closeDetail()
    })
  }
  return <form className="pod-toolbar" onSubmit={submit}>
    <label>{translate('pod.cluster_uid')}<input name="cluster" required maxLength={128} /></label>
    <label>{translate('pod.namespace')}<input name="namespace" required maxLength={63} /></label>
    <label>{translate('pod.site')}<input name="site" required maxLength={63} /></label>
    <label>{translate('pod.connector')}<input name="connector" defaultValue={connector} required maxLength={128} /></label>
    <button type="submit" disabled={busy}>{translate('pod.bind_scope')}</button>
  </form>
}
