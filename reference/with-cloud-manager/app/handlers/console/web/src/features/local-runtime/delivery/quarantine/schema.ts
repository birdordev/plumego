import { z } from 'zod'

const scopeID = z.string().min(1).refine((value) =>
  new TextEncoder().encode(value).length <= 256 && value !== '.' && value !== '..' && !/[/\\\p{Cc}]/u.test(value))

const manifest = z.strictObject({
  tenant: scopeID,
  project: scopeID,
  connector: z.string().regex(/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/),
  receipt_id: z.string().regex(/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/),
})

export function readQuarantineManifest(raw?: string) {
  if (!raw || raw.length > 4096) return undefined
  try {
    const result = manifest.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}

export function validQuarantinePath(path: string) {
  const parts = path.split('/')
  return new TextEncoder().encode(path).length <= 512 && parts.length <= 32 &&
    !/[\\\p{Cc}]/u.test(path) && parts.every((part) => part && part !== '.' && part !== '..')
}
