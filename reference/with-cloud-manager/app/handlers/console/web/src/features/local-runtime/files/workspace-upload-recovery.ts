import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'
import { translate } from '@/shared/i18n/runtime'
import { workspaceRangeSize, type WorkspaceSource } from './api'
import { decodeBase64, workspaceSHA256 } from './workspace-crypto'
import { openUploadCheckpoint, uploadManifest, type UploadCheckpoint } from './workspace-upload-checkpoint'
import { allowsWorkspacePath } from './workspace-write-actions'

const drafts = z.strictObject({
  items: z.array(z.strictObject({
    manifest: uploadManifest.strict(), expires_at: time, next_offset: z.number().int().nonnegative(),
  })),
})

export async function recoverWorkspaceUploads(target: string, site: WorkspaceSource, signal: AbortSignal) {
  if (!site.write_public_key) throw new Error(translate('workspace_files.upload_unavailable'))
  const store = await openUploadCheckpoint(target, site, signal)
  if (!store) throw new Error(translate('workspace_files.upload_batch_storage'))
  try {
    const query = new URLSearchParams({ workspace: site.name, generation: site.generation })
    const keyHash = await workspaceSHA256(decodeBase64(site.write_public_key))
    return await store.exclusive(signal, async () => {
      const { items } = await request(target + '/uploads?' + query, { signal }, drafts)
      const known = new Set((await store.list()).map((entry) => entry.manifest.id))
      const fresh: UploadCheckpoint[] = []
      for (const { manifest, next_offset: offset, expires_at: expires } of items) {
        if (manifest.workspace !== site.name || manifest.generation !== site.generation ||
          manifest.key_sha256 !== keyHash || !allowsWorkspacePath(site, 'upload', manifest.path) ||
          offset > manifest.size || (offset !== manifest.size && offset % workspaceRangeSize !== 0)) {
          throw new Error(translate('workspace_files.invalid_result'))
        }
        const expiresAt = Date.parse(expires)
        if (!known.has(manifest.id) && expiresAt > Date.now()) fresh.push({ manifest, expiresAt })
      }
      signal.throwIfAborted()
      if (fresh.length && !await store.addBatch(fresh)) throw new Error(translate('workspace_files.recover_capacity'))
      return fresh.length
    })
  } finally {
    store.close()
  }
}
