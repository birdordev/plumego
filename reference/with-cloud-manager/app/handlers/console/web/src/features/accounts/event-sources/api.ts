import { z } from 'zod'
import { pageSchema } from '../../../shared/api/page'
import { request } from '../../session/client'
import { identifier } from '../schema'

const source = z.object({
  principal: identifier, active: z.boolean(), revision: z.string().regex(/^[1-9][0-9]{0,18}$/),
})
const sources = pageSchema(source)

export type InventoryEventSource = z.infer<typeof source>

export function listEventSources(target: string, after: string, signal: AbortSignal) {
  const query = after ? '?' + new URLSearchParams({ after }) : ''
  return request(target + '/inventory-event-sources' + query, { signal }, sources)
}

export function setEventSource(target: string, principal: string, revision: string, active: boolean, signal: AbortSignal) {
  return request(target + '/inventory-event-sources/' + encodeURIComponent(principal),
    { method: 'PUT', match: revision, body: JSON.stringify({ active }), signal }, source)
}
