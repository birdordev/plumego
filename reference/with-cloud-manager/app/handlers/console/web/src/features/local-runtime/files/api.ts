import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'
import { ConsoleRequestError } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { createWorkspaceKey, decodeWorkspaceText, openWorkspaceResult, type WorkspaceReadIntent } from './workspace-crypto'

const digest = z.string().regex(/^[a-f0-9]{64}$/)
const source = z.object({ name: z.string().min(1).max(96), generation: digest, write_public_key: z.string().length(88).optional() })
const sources = z.object({ items: z.array(source).max(16) })
const safeName = z.string().min(1).max(128).refine((name) => !name.startsWith('.') && !/[/\\\r\n\u0000]/u.test(name))
const page = z.object({
  items: z.array(z.object({ name: safeName, directory: z.boolean(), bytes: z.number().int().nonnegative().optional() })).max(100),
  next: safeName.optional(),
})
const text = z.object({ path: z.string().max(512), body: z.string().max(175_000), sha256: digest })
const message = z.object({
  id: z.uuid(), status: z.enum(['pending', 'claimed', 'ready', 'unavailable']), expires_at: time,
  sealed: z.object({ public_key: z.string().length(88), nonce: z.string().length(16), data: z.string().min(24).max(349_528) }).optional(),
})

export type WorkspaceSource = z.infer<typeof source>
export type WorkspaceListing = { filter: string; descending: boolean }

export function listWorkspaces(target: string, signal: AbortSignal) {
  return request(target, { signal }, sources)
}

export async function listWorkspacePage(target: string, site: WorkspaceSource, path: string, after: string,
  listing: WorkspaceListing, signal: AbortSignal,
) {
  const { filter, descending } = listing
  const response = await readWorkspace(target, site, { action: 'list', path, after, filter: filter || undefined, descending: descending || undefined }, signal)
  return z.object({ page }).parse(response).page
}

export async function readWorkspaceText(target: string, site: WorkspaceSource, path: string, signal: AbortSignal) {
  const response = await readWorkspace(target, site, { action: 'read', path }, signal)
  const file = z.object({ text }).parse(response).text
  if (file.path !== path) throw new Error(translate('workspace_files.invalid_result'))
  return { text: decodeWorkspaceText(file.body), digest: file.sha256 }
}

async function readWorkspace(target: string, site: WorkspaceSource, input: Omit<WorkspaceReadIntent, 'id' | 'workspace' | 'generation'>, signal: AbortSignal) {
  if (!globalThis.crypto?.subtle) throw new Error(translate('workspace_files.secure_required'))
  const keys = await createWorkspaceKey()
  signal.throwIfAborted()
  const intent = { id: crypto.randomUUID(), workspace: site.name, generation: site.generation, ...input }
  const requests = target + '/requests'
  const options = { method: 'POST', body: JSON.stringify({ ...intent, public_key: keys.publicKey }), signal }
  let result = await request(requests, options, message).catch((error: unknown) => {
    if (signal.aborted || (error instanceof ConsoleRequestError && error.status < 500)) throw error
    return request(requests, options, message)
  })
  const deadline = Math.min(Date.now() + 40_000, Date.parse(result.expires_at))
  while (result.id === intent.id && (result.status === 'pending' || result.status === 'claimed') && Date.now() < deadline) {
    await waitForRead(signal)
    result = await request(requests + '/' + intent.id, { signal }, message)
  }
  if (result.id !== intent.id) throw new Error(translate('workspace_files.invalid_result'))
  if (result.status === 'unavailable') throw new Error(translate('workspace_files.unavailable'))
  if (result.status !== 'ready' || !result.sealed) throw new Error(translate('workspace_files.expired'))
  try {
    return await openWorkspaceResult(keys.privateKey, intent, result.sealed)
  } catch {
    throw new Error(translate('workspace_files.invalid_result'))
  }
}

function waitForRead(signal: AbortSignal) {
  signal.throwIfAborted()
  return new Promise<void>((resolve, reject) => {
    const timer = setTimeout(() => { signal.removeEventListener('abort', abort); resolve() }, 900)
    function abort() { clearTimeout(timer); reject(signal.reason) }
    signal.addEventListener('abort', abort, { once: true })
  })
}
