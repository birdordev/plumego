import { createContext, useState, type ReactNode } from 'react'
import { z } from 'zod'
import { translate } from '@/shared/i18n/runtime'

const revision = z.strictObject({
  commit: z.string().regex(/^[0-9a-f]{40}$/u),
  sha256: z.string().regex(/^[0-9a-f]{64}$/u),
  size: z.number().int().positive().max(256 * 1024 * 1024),
})
type Revision = z.infer<typeof revision>
export const GitRevision = createContext<Revision | undefined>(undefined)

export function parseRevision(raw: string) {
  if (raw.length > 512) return
  try { return revision.safeParse(JSON.parse(raw)).data } catch { return }
}

export function matchesRevision(expected: Revision, file: { sha256: string; size: number }) {
  return file.sha256 === expected.sha256 && file.size === expected.size
}

export function GitRelease({ children, admin }: { children: ReactNode; admin: boolean }) {
  const [raw, setRaw] = useState('')
  const expected = parseRevision(raw)
  return <>
    <p>{translate('site.git')}</p>
    {admin && <section className="container-operations-panel">
      <pre>{translate('site.extract')}</pre>
      <label>{translate('site.revision')}
        <textarea value={raw} rows={3} maxLength={512} onChange={event => setRaw(event.target.value)} />
      </label>
      {expected ? <p>{translate('kiri.commit')} <code>{expected.commit}</code></p> :
        raw && <p role="alert">{translate('workspace_files.invalid_result')}</p>}
    </section>}
    {(!raw || expected) && <GitRevision.Provider key={expected?.sha256 + ':' + expected?.commit} value={expected}>{children}</GitRevision.Provider>}
  </>
}
