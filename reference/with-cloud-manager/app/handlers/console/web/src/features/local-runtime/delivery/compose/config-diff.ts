import { z } from 'zod'

const path = z.string().max(96).regex(/^\/(?:[A-Za-z0-9][A-Za-z0-9_.-]{0,95}(?:\/[A-Za-z0-9][A-Za-z0-9_.-]{0,95}){0,3})?$/u)
const change = z.enum(['added', 'removed', 'changed'])
const display = z.string().min(1).max(300)
const version = z.string().max(128).regex(/^[A-Za-z0-9][A-Za-z0-9_.-]*$/u)

function publicValue(field: string, value: string | undefined): boolean {
  if (value === undefined) return true
  if (field === '/name') return version.safeParse(value).success
  if (field === '/services/web/environment/SITE_TITLE') return value.length <= 120 && !/[\r\n\u0000$]/u.test(value)
  if (/^\/services\/(web|database|php)\/restart$/u.test(field)) return /^(always|unless-stopped|on-failure|no)$/u.test(value)
  if (/^\/services\/(web|database|php)\/cpus$/u.test(field)) {
    return /^(0|[1-9]\d*)(\.\d*[1-9])?$/u.test(value) && Number(value) > 0 && Number(value) <= 32
  }
  if (/^\/services\/(web|database|php)\/mem_limit$/u.test(field)) {
    return /^[1-9]\d*$/u.test(value) && Number(value) <= 68719476736
  }
  return /^\/services\/[A-Za-z0-9][A-Za-z0-9_.-]*\/image$/u.test(field) &&
    /^[a-z0-9][a-z0-9._:/-]{0,220}@sha256:[a-f0-9]{64}$/u.test(value)
}

export const composeConfigDiff = z.strictObject({
  baseline: z.enum(['initial', 'verified', 'unavailable']),
  current_version: version.optional(),
  changes: z.array(z.strictObject({ path, change, before: display.optional(), after: display.optional() }).refine((item) =>
    publicValue(item.path, item.before) && publicValue(item.path, item.after) &&
    (item.change !== 'added' || item.before === undefined) && (item.change !== 'removed' || item.after === undefined))).max(64),
}).refine((diff) => new Set(diff.changes.map(({ path }) => path)).size === diff.changes.length &&
  (diff.baseline === 'verified' ? Boolean(diff.current_version) : !diff.current_version) &&
  (diff.baseline !== 'unavailable' || diff.changes.length === 0) &&
  (diff.baseline !== 'initial' || diff.changes.every((item) => item.change === 'added')))

export type ComposeConfigDiff = z.infer<typeof composeConfigDiff>
