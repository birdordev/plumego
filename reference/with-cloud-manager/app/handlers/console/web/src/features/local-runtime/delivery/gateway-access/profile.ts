import { z } from 'zod'

export const gatewayProfileLimit = 64 * 1024
export const ruleLimit = 8
const gatewayName = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/
const versionPattern = /^[a-z0-9][a-z0-9._-]{0,63}$/
const pathPrefix = /^(\/[a-zA-Z0-9_.~-]+)+$/
const policyPath = z.string().max(128).regex(pathPrefix)
  .refine((path) => path.split('/').every((part) => part !== '.' && part !== '..'))
const literal = z.string().regex(/^[ -~]{1,128}$/).refine((value) => value.trim() === value && !/[*{}]/.test(value))
const bodyLiteral = z.string().regex(/^[ -~]{1,128}$/).refine((value) => value.trim() === value)
const bodyMethods = new Set(['POST', 'PUT', 'PATCH', 'DELETE'])
const privateHeaders = new Set([
  'authorization', 'proxy-authorization', 'cookie', 'set-cookie', 'host', 'forwarded',
  'x-real-ip', 'x-api-key', 'x-auth-token', 'x-access-token', 'x-csrf-token',
])
const privateQuery = new Set([
  'token', 'accesstoken', 'refreshtoken', 'idtoken', 'apikey', 'secret', 'password',
  'signature', 'session', 'sessionid', 'credential', 'code',
])

const ruleSchema = z.strictObject({
  id: z.string().regex(gatewayName),
  path_prefix: policyPath,
  methods: z.array(z.string().regex(/^[A-Z][A-Z0-9-]{0,15}$/)).max(8).optional(),
  headers: z.record(z.string().regex(/^[A-Za-z][A-Za-z0-9-]{0,47}$/), literal).optional(),
  query: z.record(z.string().regex(/^[a-zA-Z0-9][a-zA-Z0-9._~-]{0,47}$/), literal).optional(),
  body_contains: bodyLiteral.optional(),
}).refine(({ headers, query }) => {
  const names = Object.keys(headers ?? {}).map((name) => name.toLowerCase())
  const params = Object.keys(query ?? {})
  return names.length <= 4 && new Set(names).size === names.length &&
    names.every((name) => !privateHeaders.has(name) && !name.startsWith('x-forwarded-')) &&
    params.length <= 4 && params.every((name) => !privateQuery.has(name.toLowerCase().replace(/[-_.~]/g, '')))
}).refine(({ body_contains, methods = [] }) =>
  !body_contains || (methods.length > 0 && methods.every((method) => bodyMethods.has(method))))

const cidrs = z.array(z.string().max(64).refine((value) =>
  z.cidrv4().safeParse(value).success || z.cidrv6().safeParse(value).success)).max(16).optional()
const policySchema = z.strictObject({
  allow_cidrs: cidrs,
  deny_cidrs: cidrs,
  deny_path_prefixes: z.array(policyPath).max(16).optional(),
  deny_requests: z.array(ruleSchema).max(ruleLimit).optional(),
  log_blocks: z.boolean().optional(),
}).refine(({ deny_requests = [] }) => new Set(deny_requests.map(({ id }) => id)).size === deny_requests.length)

const domain = z.string().max(253).refine((value) =>
  value.includes('.') && !z.ipv4().safeParse(value).success && value.split('.').every((part) => gatewayName.test(part)))
const profileSchema = z.looseObject({
  name: z.string().regex(gatewayName),
  version: z.string().regex(versionPattern),
  admin_socket: z.string().startsWith('/'),
  tls_port: z.number().int().min(1).max(65535),
  tls_ingress: z.record(z.string(), z.unknown()).nullable().optional(),
  lifecycle: z.literal('').optional(),
  retire_domains: z.array(z.never()).max(0).nullable().optional(),
  retirement: z.null().optional(),
  access_policy: policySchema.nullable().optional(),
  sites: z.array(z.looseObject({
    domain,
    access_policy: policySchema.nullable().optional(),
  })).max(24),
}).refine(({ sites }) => new Set(sites.map((site) => site.domain)).size === sites.length)

type GatewayProfile = z.infer<typeof profileSchema>
type Policy = z.infer<typeof policySchema>
export type RuleDraft = { id: string; path: string; methods: string; headers: string; query: string; body: string }
export type PolicyDraft = { allow: string; deny: string; paths: string; log: boolean; rules: RuleDraft[] }

export function readGatewayProfile(raw: string): GatewayProfile | undefined {
  if (new TextEncoder().encode(raw).length > gatewayProfileLimit) return undefined
  try {
    const value: unknown = JSON.parse(raw, (_key, field: unknown) => {
      if (typeof field === 'number' && Number.isInteger(field) && !Number.isSafeInteger(field)) {
        throw new Error('Unsafe gateway profile integer')
      }
      return field
    })
    const result = profileSchema.safeParse(value)
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}

export function scopeDraft(profile: GatewayProfile, scope: string): PolicyDraft {
  const policy = scope === '' ? profile.access_policy : profile.sites.find((site) => site.domain === scope)?.access_policy
  const format = (pairs?: Record<string, string>) => Object.entries(pairs ?? {}).map(([key, value]) => key + '=' + value).join('\n')
  return {
    allow: (policy?.allow_cidrs ?? []).join('\n'),
    deny: (policy?.deny_cidrs ?? []).join('\n'),
    paths: (policy?.deny_path_prefixes ?? []).join('\n'),
    log: policy?.log_blocks ?? false,
    rules: (policy?.deny_requests ?? []).map((rule) => ({
      id: rule.id, path: rule.path_prefix, methods: (rule.methods ?? []).join(' '),
      headers: format(rule.headers), query: format(rule.query), body: rule.body_contains ?? '',
    })),
  }
}

function lines(value: string) {
  return value.split(/\r?\n/).filter((line) => line.trim())
}

function predicates(value: string, foldCase: boolean) {
  const entries = new Map<string, string>()
  const names = new Set<string>()
  for (const line of lines(value)) {
    const separator = line.indexOf('=')
    if (separator < 1) return undefined
    const key = line.slice(0, separator)
    const name = foldCase ? key.toLowerCase() : key
    if (names.has(name)) return undefined
    names.add(name)
    entries.set(key, line.slice(separator + 1))
  }
  return Object.fromEntries(entries)
}

export function compilePolicy(draft: PolicyDraft, splitTLS: boolean): Policy | null | undefined {
  const allow = lines(draft.allow)
  const deny = lines(draft.deny)
  const paths = lines(draft.paths)
  if (splitTLS && (allow.length || deny.length)) return undefined
  const rules = []
  for (const rule of draft.rules) {
    const headers = predicates(rule.headers, true)
    const query = predicates(rule.query, false)
    if (!headers || !query) return undefined
    const methods = rule.methods.split(/\s+/).filter(Boolean)
    rules.push({
      id: rule.id, path_prefix: rule.path, methods: methods.length ? methods : undefined,
      headers: Object.keys(headers).length ? headers : undefined,
      query: Object.keys(query).length ? query : undefined,
      body_contains: rule.body || undefined,
    })
  }
  if (!allow.length && !deny.length && !paths.length && !rules.length && !draft.log) return null
  const result = policySchema.safeParse({
    allow_cidrs: allow.length ? allow : undefined, deny_cidrs: deny.length ? deny : undefined,
    deny_path_prefixes: paths.length ? paths : undefined, deny_requests: rules.length ? rules : undefined,
    log_blocks: draft.log || undefined,
  })
  return result.success ? result.data : undefined
}

export function gatewayCandidate(profile: GatewayProfile, version: string, changes: ReadonlyMap<string, PolicyDraft>) {
  if (!versionPattern.test(version) || version === profile.version) return undefined
  const compiled = new Map<string, Policy | null>()
  for (const [scope, draft] of changes) {
    if (scope && !profile.sites.some((site) => site.domain === scope)) return undefined
    const policy = compilePolicy(draft, Boolean(profile.tls_ingress))
    if (policy === undefined) return undefined
    const before = compilePolicy(scopeDraft(profile, scope), Boolean(profile.tls_ingress))
    if (JSON.stringify(policy) !== JSON.stringify(before)) compiled.set(scope, policy)
  }
  if (compiled.size === 0) return undefined
  const gatewayPolicy = compiled.get('')
  const candidate = {
    ...profile, version,
    access_policy: gatewayPolicy === null ? undefined : gatewayPolicy ?? profile.access_policy,
    sites: profile.sites.map((site) => {
      const policy = compiled.get(site.domain)
      if (policy === undefined) return site
      return { ...site, access_policy: policy ?? undefined }
    }),
  }
  const raw = JSON.stringify(candidate, null, 2) + '\n'
  if (new TextEncoder().encode(raw).length > gatewayProfileLimit) return undefined
  return { raw, filename: candidate.name + '-' + version + '.json', scopes: Array.from(compiled.keys()) }
}
