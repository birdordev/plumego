import { z } from 'zod'

const hash = z.string().regex(/^[a-f0-9]{64}$/u)
const label = z.string().regex(/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/u)
const port = z.number().int().min(1).max(65535)
const target = z.strictObject({ name: label, version: label, generation: hash })

export const firewallTargets = z.record(hash, target)

const summary = z.strictObject({
  host_sha256: hash,
  current_rules: z.number().int().nonnegative().max(1 << 20),
  protected_tcp: z.array(port).min(1).max(64),
  protected_udp: z.array(port).max(64).optional(),
  block: z.array(z.strictObject({
    source: z.union([z.cidrv4(), z.cidrv6()]),
    protocol: z.enum(['tcp', 'udp']),
    port,
  })).max(128).optional(),
  scan_scope: label.optional(),
  scan_ports: z.array(port).min(3).max(64).optional(),
  rollback_seconds: z.number().int().min(30).max(300),
}).refine(({ protected_tcp, protected_udp, scan_scope, scan_ports, block }) =>
  protected_tcp.length + (protected_udp?.length ?? 0) <= 64 && Boolean(scan_scope) === Boolean(scan_ports) &&
  (block?.every(rule => !(rule.protocol === 'tcp' ? protected_tcp : protected_udp)?.includes(rule.port)) ?? true))

const manifest = z.strictObject({ target, intent_sha256: hash, summary })
export type FirewallPlan = z.infer<typeof manifest>

export function readFirewallPlan(raw: string | undefined) {
  if (!raw || raw.length > (16 << 10)) return undefined
  try {
    const result = manifest.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}
