import { useId, useState, type FormEvent } from 'react'
import { translate } from '@/shared/i18n/runtime'
import type { WorkspaceListing } from './api'

export function WorkspaceBreadcrumbs({ path, open }: { path: string; open: (path: string) => void }) {
  const parts = path === '.' ? [] : path.split('/')
  if (parts.length === 0) return <p>{translate('workspace_files.root')}</p>
  return <nav aria-label={translate('workspace_files.breadcrumbs')}>
    <ol className="workspace-file-crumbs">
      <li><button type="button" onClick={() => open('.')}>{translate('workspace_files.root')}</button></li>
      {parts.map((name, index) => {
        const prefix = parts.slice(0, index + 1).join('/')
        return <li key={prefix}>{prefix === path ? <span aria-current="location">{name}</span> :
          <button type="button" onClick={() => open(prefix)}>{name}</button>}</li>
      })}
    </ol>
  </nav>
}

export function WorkspaceListingControls({ value, apply }: { value: WorkspaceListing; apply: (query: WorkspaceListing) => void }) {
  const order = useId()
  const [input, setInput] = useState(value.filter)
  const [descending, setDescending] = useState(value.descending)
  const filter = input.trim()
  const invalid = filter.length > 128 || new TextEncoder().encode(filter).byteLength > 128 || /[/\\\r\n\u0000]/u.test(filter)

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!invalid) apply({ filter, descending })
  }

  return <form className="row-actions" onSubmit={submit}>
    <label>{translate('workspace_files.filter')}
      <input type="search" value={input} aria-invalid={invalid} onChange={(event) => setInput(event.target.value)} />
    </label>
    <div>
      <label htmlFor={order}>{translate('workspace_files.order')}</label>
      <select id={order} value={descending ? 'desc' : 'asc'} onChange={(event) => setDescending(event.target.value === 'desc')}>
        <option value="asc">{translate('workspace_files.ascending')}</option>
        <option value="desc">{translate('workspace_files.descending')}</option>
      </select>
    </div>
    <button type="submit" disabled={invalid || (filter === value.filter && descending === value.descending)}>{translate('workspace_files.apply')}</button>
    {invalid ? <p role="alert">{translate('workspace_files.invalid_filter')}</p> : null}
  </form>
}
