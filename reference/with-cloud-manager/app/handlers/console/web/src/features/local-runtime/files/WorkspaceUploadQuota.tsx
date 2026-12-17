import { useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import { projectURL } from '@/features/session/project'
import { changeWorkspaceUploadQuota, readWorkspaceUploadQuota, type WorkspaceUploadQuota as Quota } from './workspace-upload-quota'
import { WorkspaceUploadUsage } from './WorkspaceUploadUsage'

const mebibyte = 1024 * 1024

export function WorkspaceUploadQuota() {
  const [refresh, setRefresh] = useState(0)
  const [saved, setSaved] = useState(false)
  const target = projectURL() + '/file-workspace-upload-quota'
  const result = useMonitorRead(target, readWorkspaceUploadQuota, 20_000, refresh)
  const state = result?.data
  return <div>
    {!result ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {result?.failed ? <p role="alert">{requestErrorMessage(result.error)}</p> : null}
    {state ? <>
      <p>{translate('upload_quota.usage', state.active, state.session_limit,
        new Intl.NumberFormat(consoleLocale, { maximumFractionDigits: 7 }).format(state.reserved_bytes / mebibyte),
        new Intl.NumberFormat(consoleLocale, { maximumFractionDigits: 7 }).format(state.byte_limit / mebibyte))}</p>
      {state.usage && <WorkspaceUploadUsage key={target} usage={state.usage} target={target} stale={!!result?.failed}
        reload={() => { setSaved(false); setRefresh((previous) => previous + 1) }} />}
      <UploadQuotaForm key={target + '/' + state.revision} state={state} target={target}
        reload={() => { setSaved(true); setRefresh((previous) => previous + 1) }} />
    </> : null}
    {saved ? <p role="status">{translate('upload_quota.saved')}</p> : null}
  </div>
}

function UploadQuotaForm({ state, target, reload }: { state: Quota; target: string; reload: () => void }) {
  const [sessions, setSessions] = useState(String(state.session_limit))
  const [size, setSize] = useState(String(state.byte_limit / mebibyte))
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const byteLimit = Math.round(Number(size) * mebibyte)
  const sessionLimit = Number(sessions)
  const changed = byteLimit !== state.byte_limit || sessionLimit !== state.session_limit

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending || !changed || size === '' || sessions === '' || !Number.isSafeInteger(byteLimit) ||
      byteLimit < 0 || byteLimit > state.max_bytes || !Number.isSafeInteger(sessionLimit) ||
      sessionLimit < 0 || sessionLimit > state.max_sessions) return
    setPending(true)
    setError('')
    try {
      await changeWorkspaceUploadQuota(target, { revision: state.revision, session_limit: sessionLimit, byte_limit: byteLimit })
      reload()
    } catch (error: unknown) {
      setError(requestErrorMessage(error))
    } finally {
      setPending(false)
    }
  }

  return <form onSubmit={save}>
    <p>{translate('upload_quota.hint')}</p>
    <div className="row-actions">
      <label>{translate('upload_quota.session_limit')}
        <input type="number" required min={0} max={state.max_sessions} step={1} value={sessions} disabled={pending}
          onChange={(event) => setSessions(event.target.value)} />
      </label>
      <label>{translate('upload_quota.byte_limit')}
        <input type="number" required min={0} max={state.max_bytes / mebibyte} step="any" value={size} disabled={pending}
          onChange={(event) => setSize(event.target.value)} />
      </label>
      <button type="submit" disabled={pending || !changed}>{translate('upload_quota.save')}</button>
    </div>
    {error ? <p role="alert">{error}</p> : null}
  </form>
}
