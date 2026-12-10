import { z } from 'zod'
import { request } from '@/features/session/client'

const catalog = z.object({
  templates: z.array(z.object({ name: z.string(), database: z.boolean(), requires_image: z.boolean() })),
  status: z.enum(['online', 'offline', 'pending', 'revoked']),
  compose: z.boolean(),
  kubernetes: z.boolean(),
  linux: z.boolean(),
})

export function readSiteCatalog(target: string, signal: AbortSignal) {
  return request(target, { signal }, catalog)
}

const siteName = z.string().regex(/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/)
const image = z.string().regex(/^[a-z0-9][a-z0-9._:/-]{0,220}@sha256:[a-f0-9]{64}$/)
const dbName = z.string().regex(/^[a-z][a-z0-9_]{0,62}$/)
const siteSpec = z.object({
  name: siteName, version: z.string().regex(/^[a-z0-9][a-z0-9._-]{0,63}$/), image,
  database: z.object({ image, name: dbName, user: dbName, credentials: siteName }),
  lnmp: z.object({ php_image: image, content_volume: siteName, root_credentials: siteName }),
}).refine((site) => {
  const { database, lnmp } = site
  return database.user !== 'root' && !['mysql', 'sys', 'performance_schema', 'information_schema', 'postgres', 'template0', 'template1'].includes(database.name) &&
    new Set([database.credentials, lnmp.content_volume, lnmp.root_credentials, site.name + '-mysql']).size === 4
})

export function makeLNMPSpec(fields: FormData) {
  function entry(key: string) {
    const value = fields.get(key)
    return typeof value === 'string' ? value.trim() : ''
  }
  const result = siteSpec.safeParse({
    name: entry('name'), version: entry('version'), image: entry('image'),
    database: {
      image: entry('mysql_image'), name: entry('database'), user: entry('database_user'), credentials: entry('database_credentials'),
    },
    lnmp: { php_image: entry('php_image'), content_volume: entry('content'), root_credentials: entry('admin_credentials') },
  })
  if (!result.success) return undefined
  return { ...result.data, template: 'lnmp', port: 8080, health_path: '/readyz' }
}
