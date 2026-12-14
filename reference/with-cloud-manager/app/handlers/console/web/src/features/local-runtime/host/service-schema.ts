import { z } from 'zod'
import { localPlan } from '../delivery/api'

export const hostServiceControls = z.array(z.object({
  name: z.string().min(1).max(128), version: z.string().min(1).max(128),
  unit: z.string().regex(/^plumego-site-[a-z0-9][a-z0-9-]{0,60}\.service$/u),
  active: z.string().min(1).max(32), detail: z.string().min(1).max(128),
  plans: z.array(localPlan.refine((plan) => plan.kind === 'site-systemd' && Boolean(plan.resource))).max(2),
})).max(16)
