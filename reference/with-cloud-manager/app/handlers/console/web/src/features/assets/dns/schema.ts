import { z } from 'zod'
import { account, time } from '@/shared/api/fields'
import { dnsCAACaps, dnsCAAValue } from './caa'

const zoneId = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$/)

export const dnsRecordSchema = z.object({
  id: zoneId, name: z.string().min(1), type: z.string(), status: z.string(),
  ttl: z.number().int().nonnegative(), value_count: z.number().int().nonnegative(),
  line: z.string().optional(), values: z.array(z.string()).optional(), txt_manageable: z.boolean().optional(),
})

export const dnsPageSchema = z.object({
  observed_at: time, records: z.array(dnsRecordSchema).max(100),
  total: z.number().int().nonnegative(), next_offset: z.number().int().positive().optional(),
})

const dnsRecordTarget = { account, asset_id: zoneId, record_id: zoneId, observed_at: time }
export const dnsRecordTypes = { ipv4: 'A', ipv6: 'AAAA', cname: 'CNAME', mx: 'MX', txt: 'TXT', caa: 'CAA' } as const

export const dnsTXTCaps = { valueLength: 255, huaweiValueCount: 50 } as const
const txtValue = z.string().min(1).max(dnsTXTCaps.valueLength)
  .refine((value) => value.trim() === value && !/[^\x20-\x7e]|["\\]/.test(value))

const aliasTarget = z.string().max(254)
  .regex(/^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.?$/i)
  .refine((value) => value.replace(/\.$/, '').length <= 253 && !z.ipv4().safeParse(value.replace(/\.$/, '')).success)

function mailExchange(provider: string) {
  const [min, max] = provider === 'alibaba-ecs' ? [1, 50] : [0, 65535]
  return z.string().max(260).refine((value) => {
    const [priority = '', host, extra] = value.trim().split(/\s+/)
    const rank = Number(priority)
    return !extra && /^\d+$/.test(priority) && rank >= min && rank <= max && aliasTarget.safeParse(host).success
  })
}

export const dnsDeletionInputSchema = z.strictObject(dnsRecordTarget)
export function dnsExplicitUpdateType(type: string) {
  if (type === dnsRecordTypes.txt || type === dnsRecordTypes.caa) return type
}

export function dnsUpdateInputSchema(type: string, provider: string) {
  const schemas: Record<string, z.ZodType<string>> = {
    [dnsRecordTypes.cname]: aliasTarget,
    [dnsRecordTypes.ipv4]: z.ipv4(),
    [dnsRecordTypes.ipv6]: z.ipv6(),
    [dnsRecordTypes.mx]: mailExchange(provider),
    [dnsRecordTypes.txt]: txtValue,
    [dnsRecordTypes.caa]: dnsCAAValue,
  }
  const value = schemas[type] ?? z.never()
  const limit = dnsValueLimit(type, provider)
  const explicitType = dnsExplicitUpdateType(type)
  return z.strictObject({
    ...dnsRecordTarget, values: z.array(value).min(1).max(limit),
    ttl: z.number().int().min(1).max(604800),
    type: explicitType ? z.literal(explicitType) : z.undefined().optional(),
  })
}

export function dnsValueLimit(type: string, provider: string) {
  if (type === dnsRecordTypes.cname || provider !== 'huawei-ecs') return 1
  if (type === dnsRecordTypes.txt) return dnsTXTCaps.huaweiValueCount
  if (type === dnsRecordTypes.caa) return dnsCAACaps.huaweiValueCount
  return type === dnsRecordTypes.mx ? 50 : 128
}

export const dnsStatusInputSchema = z.strictObject({ ...dnsRecordTarget, enabled: z.boolean() })

const dnsCreationFields = {
  account, asset_id: zoneId, observed_at: time,
  name: z.string().trim().min(1).max(254), ttl: z.number().int().min(1).max(604800),
}
export function dnsCreationInputSchema(provider: string) {
  return z.discriminatedUnion('type', [
    z.strictObject({ ...dnsCreationFields, type: z.literal(dnsRecordTypes.ipv4), value: z.ipv4() }),
    z.strictObject({ ...dnsCreationFields, type: z.literal(dnsRecordTypes.ipv6), value: z.ipv6() }),
    z.strictObject({ ...dnsCreationFields, type: z.literal(dnsRecordTypes.cname), value: aliasTarget }),
    z.strictObject({ ...dnsCreationFields, type: z.literal(dnsRecordTypes.mx), value: mailExchange(provider) }),
    z.strictObject({ ...dnsCreationFields, type: z.literal(dnsRecordTypes.txt), value: txtValue }),
    z.strictObject({ ...dnsCreationFields, type: z.literal(dnsRecordTypes.caa), value: dnsCAAValue }),
  ])
}
