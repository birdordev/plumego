import { z } from 'zod'
import { translate } from '@/shared/i18n/runtime'

export const restartPolicies = ['unless-stopped', 'always', 'on-failure', 'no'] as const
const service = z.strictObject({
  cpu_millis: z.number().int().min(100).max(32000).optional(),
  memory_mib: z.number().int().min(64).max(65536).optional(),
  restart: z.enum(restartPolicies).optional(),
})

export const composeDraft = z.strictObject({
  title: z.string().min(1).refine((value) => new TextEncoder().encode(value).length <= 120 &&
    !/[\r\n\u0000$]/u.test(value) && Boolean(value.trim())).optional(),
  tuning: z.strictObject({ web: service.optional(), database: service.optional(), php: service.optional() }),
})

type Draft = z.infer<typeof composeDraft>
type Service = keyof Draft['tuning']

export function composeEditableServices(template: string): Service[] {
  if (template === 'lnmp') return ['web', 'database', 'php']
  if (template === 'web-postgres') return ['web', 'database']
  return ['web']
}

export function validDraftTemplate(draft: Draft, template: string) {
  const services = composeEditableServices(template)
  return (!draft.title || template === 'static-site') &&
    Object.entries(draft.tuning).every(([key, value]) => !Object.keys(value).length || services.includes(key as Service))
}

export function composeDraftInput(form: FormData, template: string) {
  function text(key: string) {
    const value = form.get(key)
    return typeof value === 'string' && value !== '' ? value : undefined
  }
  function number(key: string) {
    const value = text(key)
    return value === undefined ? undefined : Number(value)
  }
  const tuning = Object.fromEntries(composeEditableServices(template).flatMap((service) => {
    const fields = {
      cpu_millis: number(service + '_cpu'),
      memory_mib: number(service + '_memory'),
      restart: text(service + '_restart'),
    }
    return Object.values(fields).some((value) => value !== undefined) ? [[service, fields]] : []
  }))
  const parsed = composeDraft.safeParse({ title: text('site_title'), tuning })
  if (!parsed.success) throw new Error(translate('ui.check_the_highlighted_fields_and_try_again'))
  return { draft: parsed.data }
}
