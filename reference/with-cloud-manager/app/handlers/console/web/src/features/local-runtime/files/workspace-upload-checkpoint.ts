import { z } from 'zod'
import { sessionSnapshot } from '@/features/session/store'
import { workspaceDownloadLimit, type WorkspaceSource } from './api'
import { workspaceSHA256 } from './workspace-crypto'

const prefix = 'plumego.workspace.upload.v1:'
const digest = z.string().regex(/^[a-f0-9]{64}$/u)
export const uploadManifest = z.object({ id: z.uuid(), workspace: z.string(), generation: digest,
  path: z.string().min(1).max(512), sha256: digest, key_sha256: digest,
  size: z.number().int().min(0).max(workspaceDownloadLimit) })
const checkpoint = z.object({ manifest: uploadManifest, expiresAt: z.number().int().positive() })
export type UploadCheckpoint = z.infer<typeof checkpoint>

export async function workspaceUploadStorageKey(target: string, site: WorkspaceSource) {
  const profile = sessionSnapshot()?.profile
  if (!profile || !globalThis.crypto?.subtle) return undefined
  const scope = JSON.stringify([profile.tenant, profile.principal, profile.csrf, target, site.name, site.generation, site.write_public_key])
  return prefix + await workspaceSHA256(new TextEncoder().encode(scope))
}

export function readUploadCheckpoint(key: string | undefined) {
  if (!key) return undefined
  try {
    const storage = sessionStorage
    let current: UploadCheckpoint | undefined
    for (let index = storage.length - 1; index >= 0; index--) {
      const name = storage.key(index)
      if (!name?.startsWith(prefix)) continue
      try {
        const saved = checkpoint.parse(JSON.parse(storage.getItem(name) ?? 'null'))
        if (saved.expiresAt <= Date.now()) storage.removeItem(name)
        else if (name === key) current = saved
      } catch {
        storage.removeItem(name)
      }
    }
    return current
  } catch {
    return undefined
  }
}

export function writeUploadCheckpoint(key: string | undefined, value?: UploadCheckpoint) {
  if (!key) return
  try {
    if (value) sessionStorage.setItem(key, JSON.stringify(value))
    else sessionStorage.removeItem(key)
  } catch {
    // Storage can be denied by the browser. In-panel resume remains available.
  }
}
