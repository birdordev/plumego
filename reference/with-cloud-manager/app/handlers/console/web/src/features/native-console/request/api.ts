import { z } from 'zod'
import { revision } from '../../../shared/api/fields'
import { request } from '../../session/client'
import { grantSchema } from '../schema'

const availabilitySchema = z.object({ ownership_revision: revision })

export function readNativeConsoleAvailability(target: string, signal: AbortSignal) {
  return request(target, { signal }, availabilitySchema)
}

export function requestGrant(target: string, revision: number, key: string, body: string) {
  return request(target, { method: 'POST', key, match: revision, body }, grantSchema)
}
