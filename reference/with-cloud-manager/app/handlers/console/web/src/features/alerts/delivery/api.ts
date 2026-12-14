import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'

export const deliveryReasons = [
  'network_error', 'service_unavailable', 'server_error', 'rate_limited', 'timeout', 'receiver_rejected',
  'invalid_destination', 'invalid_http_status', 'lease_exhausted', 'invalid_alert_mail', 'smtp_tls_identity',
  'smtp_rejected', 'smtp_unavailable', 'sms_unconfirmed', 'unknown',
] as const

const sink = z.string().regex(/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/)
const failure = z.object({
  sink,
  id: z.uuid(),
  alert_id: z.uuid(),
  topic: z.enum(['project.alert.opened', 'project.alert.resolved']),
  channel: z.enum(['webhook', 'smtp', 'wecom', 'feishu', 'dingtalk', 'tencent_sms']),
  rule: z.string(),
  attempts: z.number().int().nonnegative(),
  failed_at: time,
  reason: z.enum(deliveryReasons),
  http_status: z.number().int().min(100).max(599).optional(),
  retry_available: z.boolean(),
  requeued_at: time.optional(),
  delivery_status: z.enum(['pending', 'delivered', 'failed', 'unavailable']),
})
const page = z.object({ items: z.array(failure).max(100), next: z.string().max(400).optional() })
const receipt = z.object({ sink, id: z.uuid(), failed_at: time, requeued_at: time })

export type AlertDeliveryFailure = z.infer<typeof failure>

export function readDeliveryFailures(path: string, signal: AbortSignal) {
  return request(path, { signal }, page)
}

export function retryAlertDelivery(path: string, data: AlertDeliveryFailure) {
  const destination = encodeURIComponent(sink.parse(data.sink))
  const id = z.uuid().parse(data.id)
  const body = JSON.stringify({ failed_at: time.parse(data.failed_at) })
  return request(`${path}/${destination}/${id}/retry`, { method: 'POST', body }, receipt)
}
