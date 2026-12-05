import { z } from 'zod'
import { time } from '@/shared/api/fields'

const text = z.string()
const integer = z.number().int()
const flag = z.boolean()

export const computeIntents = {
  volume_creation_intent: z.object({
    name: text, zone: text, disk_type: text, size_gib: integer.positive(), encrypted: flag,
  }).optional(),
  volume_release_intent: z.object({ name: text, size_gib: integer.positive(), ownership_revision: integer.positive() }).optional(),
  volume_resize_intent: z.object({
    current_gib: integer.positive(), target_gib: integer.positive(), ownership_revision: integer.positive(),
  }).optional(),
  instance_resize_intent: z.object({
    current_type: text, target_type: text, accept_auto_start: flag, ownership_revision: integer.positive(),
  }).optional(),
  power_correction_intent: z.object({
    desired_revision: z.string().regex(/^[1-9][0-9]{0,18}$/),
    desired_state: z.enum(['running', 'stopped']),
    observed_state: z.enum(['running', 'stopped']),
    observed_at: time,
    source: z.enum(['inventory_snapshot', 'operation_readback']),
  }).optional(),
  instance_retirement_intent: z.object({ system_disk_id: text, disk_ownership_revision: integer.positive(), can_retry_observation: z.boolean().optional() }).optional(),
  workload_scale_intent: z.object({
    uid: text, namespace: text, kind: text, name: text, current_replicas: integer, replicas: integer,
  }).optional(),
  workload_restart_intent: z.object({
    uid: text, namespace: text, kind: text, name: text, generation: text, replicas: integer.positive(), snapshot: z.guid(),
  }).optional(),
  cronjob_suspension_intent: z.object({
    uid: text, namespace: text, name: text, generation: text, suspended: flag,
    snapshot: z.guid(), kubernetes_version: text, version_observed_at: time,
  }).optional(),
  node_scheduling_intent: z.object({
    uid: text, name: text, unschedulable: flag, snapshot: z.guid(), ownership_revision: text,
  }).optional(),
  node_drain_intent: z.object({
    uid: text, name: text, fingerprint: text, snapshot: z.guid(), ownership_revision: text,
    steps: z.array(z.object({
      ordinal: integer.positive(), namespace: text, name: text, uid: text,
      storage_fingerprint: z.string().regex(/^[0-9a-f]{64}$/).optional(),
      phase: z.enum(['pending', 'armed', 'absent']), sends: integer.nonnegative(),
    })).max(512),
  }).optional(),
  image_copy_intent: z.object({
    account: text, region: text, asset_id: text, source_revision: integer, destination_account: text,
    destination_region: text, name: text, can_retry_observation: flag.optional(),
  }).optional(),
  image_creation_intent: z.object({ name: text, instance_id: text, instance_revision: integer }).optional(),
  image_deletion_intent: z.object({ name: text, ownership_revision: integer }).optional(),
  snapshot_intent: z.object({
    name: text, volume_id: text, volume_revision: integer, allow_attached: flag.optional(),
    class: text.optional(), can_retry_observation: flag.optional(),
  }).optional(),
  snapshot_restore_intent: z.object({
    snapshot_id: text, snapshot_class: text, source_volume_id: text, source_volume_revision: integer,
    name: text, zone: text, disk_type: text, size_gib: integer, encrypted: flag,
  }).optional(),
}
