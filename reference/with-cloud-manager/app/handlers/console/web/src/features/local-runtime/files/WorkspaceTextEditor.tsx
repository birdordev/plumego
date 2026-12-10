import { useId, useState, type FormEvent } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import type { WorkspaceSource } from './api'
import { prepareWorkspaceEdit, submitWorkspaceEdit } from './workspace-edits'

const normalizeNewlines = (text: string) => text.replace(/\r\n?/gu, '\n')

export function WorkspaceTextEditor({ target, site, path, original, digest }: {
  target: string; site: WorkspaceSource; path: string; original: string; digest: string
}) {
  const field = useId()
  const [editing, setEditing] = useState(false)
  const [draft, setDraft] = useState(normalizeNewlines(original))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [accepted, setAccepted] = useState('')
  const [pending, setPending] = useState<Awaited<ReturnType<typeof prepareWorkspaceEdit>>>()

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy) return
    setBusy(true)
    setError('')
    try {
      const usesCRLF = original.includes('\r\n') && !/[\r\n]/u.test(original.replaceAll('\r\n', ''))
      const input = pending ?? await prepareWorkspaceEdit(target, site, path, digest, usesCRLF ? draft.replaceAll('\n', '\r\n') : draft)
      setPending(input)
      setAccepted(await submitWorkspaceEdit(target, input))
      setDraft('')
      setPending(undefined)
    } catch (failure) {
      if (failure instanceof ConsoleRequestError && failure.status < 500 && failure.status !== 408 && failure.status !== 429) {
        setPending(undefined)
      }
      setError(requestErrorMessage(failure))
    } finally {
      setBusy(false)
    }
  }

  if (accepted) return <p role="status">{translate('workspace_files.edit_submitted', accepted)}</p>
  if (!editing) return <button type="button" onClick={() => setEditing(true)}>{translate('workspace_files.edit')}</button>
  return <form className="workspace-file-editor" onSubmit={submit}>
    <label htmlFor={field}>{translate('workspace_files.edit_label')}</label>
    <textarea id={field} value={draft} rows={12} spellCheck={false} disabled={busy || !!pending}
      onChange={(event) => setDraft(event.target.value)} />
    <p>{translate('workspace_files.edit_review')}</p>
    {error ? <p role="alert">{error}</p> : null}
    <div className="row-actions">
      <button disabled={busy || (!pending && draft === normalizeNewlines(original))} type="submit">
        {pending && !busy ? translate('workspace_files.edit_retry') : translate('workspace_files.edit_submit')}
      </button>
      <button disabled={busy} type="button" onClick={() => {
        setEditing(false)
        setError('')
        if (!pending) setDraft(normalizeNewlines(original))
      }}>{translate('workspace_files.edit_close')}</button>
    </div>
  </form>
}
