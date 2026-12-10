import { useId, useMemo, useState, type FormEvent } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import type { WorkspaceSource } from './api'
import { WorkspaceDiffPreview } from './WorkspaceDiffPreview'
import { normalizeWorkspaceText, workspaceDraftText } from './workspace-diff'
import { prepareWorkspaceEdit, submitWorkspaceEdit, workspaceEditMaxBytes } from './workspace-edits'

export function WorkspaceTextEditor({ target, site, path, original, digest }: {
  target: string; site: WorkspaceSource; path: string; original: string; digest: string
}) {
  const field = useId()
  const baselineDraft = useMemo(() => normalizeWorkspaceText(original), [original])
  const [editing, setEditing] = useState(false)
  const [draft, setDraft] = useState(baselineDraft)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [accepted, setAccepted] = useState('')
  const [pending, setPending] = useState<Awaited<ReturnType<typeof prepareWorkspaceEdit>>>()

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy || (!pending && (unchanged || invalid))) return
    setBusy(true)
    setError('')
    try {
      const input = pending ?? await prepareWorkspaceEdit(target, site, path, digest, proposed)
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
  const unchanged = draft === baselineDraft
  const tooLong = draft.length > workspaceEditMaxBytes
  const proposed = unchanged || tooLong ? original : workspaceDraftText(original, draft)
  const invalid = tooLong || proposed.includes('\x00') || new TextEncoder().encode(proposed).byteLength > workspaceEditMaxBytes
  return <form className="workspace-file-editor" onSubmit={submit}>
    <label htmlFor={field}>{translate('workspace_files.edit_label')}</label>
    <textarea id={field} value={draft} rows={12} spellCheck={false} aria-invalid={invalid} disabled={busy || !!pending}
      onChange={(event) => setDraft(event.target.value)} />
    {invalid ? <p role="alert">{translate('workspace_files.edit_invalid')}</p> :
      <WorkspaceDiffPreview original={original} draft={proposed} />}
    <p>{translate('workspace_files.edit_review')}</p>
    {error ? <p role="alert">{error}</p> : null}
    <div className="row-actions">
      <button disabled={busy || (!pending && (unchanged || invalid))} type="submit">
        {pending && !busy ? translate('workspace_files.edit_retry') : translate('workspace_files.edit_submit')}
      </button>
      <button disabled={busy} type="button" onClick={() => {
        setEditing(false)
        setError('')
        if (!pending) setDraft(baselineDraft)
      }}>{translate('workspace_files.edit_close')}</button>
    </div>
  </form>
}
