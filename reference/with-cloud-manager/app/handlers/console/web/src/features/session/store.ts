import type { z } from 'zod'
import type { sessionSchema } from './schema'

export type Profile = z.infer<typeof sessionSchema>
export type Project = Profile['projects'][number]
export type Session = Readonly<{ profile: Profile; project: Project }>

let current: Session | null = null
let tenantProfile: Profile | null = null
const listeners = new Set<() => void>()

export function sessionSnapshot() {
  return current
}

export function setSession(session: Session | null) {
  if (session === current && tenantProfile === null) return
  current = session
  tenantProfile = null
  listeners.forEach((notify) => notify())
}

export function tenantProfileSnapshot() {
  return tenantProfile
}

export function setTenantProfile(profile: Profile) {
  if (current === null && tenantProfile === profile) return
  current = null
  tenantProfile = profile
  listeners.forEach((notify) => notify())
}

export function subscribeSession(notify: () => void) {
  listeners.add(notify)
  return () => { listeners.delete(notify) }
}
