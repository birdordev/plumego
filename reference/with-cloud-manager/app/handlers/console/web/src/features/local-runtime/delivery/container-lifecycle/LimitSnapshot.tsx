import { useEffect, useState } from 'react'
import { z } from 'zod'
import { translate } from '@/shared/i18n/runtime'
import { dateText } from '@/features/local-runtime/format'
import type { containerResourceLimits } from './schema'

export const limitObservation = z.strictObject({
  observed_at: z.iso.datetime({ offset: true }),
  state: z.enum(['absent', 'created', 'exited', 'paused', 'running', 'unavailable']),
  hierarchy: z.strictObject({
    cpu_quota_us: z.int().positive().max(32000000).optional(),
    cpu_period_us: z.int().positive().max(1000000).optional(),
    memory_bytes: z.int().nonnegative().max(65536 * 1048576).optional(),
    cpu_constrained: z.boolean(),
    memory_constrained: z.boolean(),
  }).optional(),
}).refine(({ state, hierarchy }) => (state === 'running' || state === 'paused') === Boolean(hierarchy))

type Props = {
  limits: z.infer<typeof containerResourceLimits>
  sample?: z.infer<typeof limitObservation>
}

export function LimitSnapshot({ limits, sample }: Props) {
  const expiry = sample ? Date.parse(sample.observed_at) + 60000 : 0
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    if (!expiry) return
    const timer = setTimeout(() => setNow(Date.now()), Math.max(0, expiry - Date.now()))
    return () => clearTimeout(timer)
  }, [expiry])
  if (!sample || now >= expiry) return <p>{translate('container_lifecycle.no_sample')}</p>
  const h = sample.hierarchy
  return <section>
    <strong>{translate('container_lifecycle.snapshot')}</strong> · {dateText(sample.observed_at)}
    {sample.state === 'unavailable' ? <p role="alert">{translate('container_lifecycle.sample_failed')}</p>
      : !h ? <p>{translate('container_lifecycle.inactive')}</p>
      : <>
        <p>{translate('container_lifecycle.comparison')}</p>
        {h.cpu_quota_us && h.cpu_period_us && <div>{translate('container_lifecycle.cpu_values', limits.cpu_millis, Number((1000 * h.cpu_quota_us / h.cpu_period_us).toPrecision(8)))}</div>}
        {h.memory_bytes !== undefined && <div>{translate('container_lifecycle.memory_values', limits.memory_mib, h.memory_bytes / 1048576)}</div>}
        {(h.cpu_constrained || h.memory_constrained) && <strong>{translate('container_lifecycle.parent_limit')}</strong>}
      </>}
  </section>
}
