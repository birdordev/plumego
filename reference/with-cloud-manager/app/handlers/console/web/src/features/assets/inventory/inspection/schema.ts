import { z } from 'zod'
import { time } from '@/shared/api/fields'
import { pageSchema } from '@/shared/api/page'
import { bareMetalHardwareSchema } from '@/features/assets/bare-metal/hardware-schema'
import { instanceType } from '@/features/assets/instances/schema'
import { assetSchema } from '@/features/assets/schema'
import { volumeSchema } from '@/features/assets/volumes/schema'

const assetChange = z.object({
  account: z.string(), region: z.string(), kind: z.string(), asset_id: z.string(), action: z.string(),
  name: z.string(), status: z.string(), occurred_at: time,
  previous_name: z.string().optional(), previous_status: z.string().optional(),
  instance_type: instanceType.optional(), previous_instance_type: instanceType.optional(),
  volume: volumeSchema.optional(), previous_volume: volumeSchema.optional(),
  bare_metal: bareMetalHardwareSchema.optional(), previous_bare_metal: bareMetalHardwareSchema.optional(),
})

const relation = z.object({ kind: z.string(), id: z.string(), relation: z.string(), name: z.string() })

export const assetHistoryPage = pageSchema(assetChange)
export const assetTopologyPage = z.object({
  nodes: z.array(z.object({ asset: assetSchema, links: z.array(relation) })), next: z.string().optional(),
})

export type AssetHistoryPage = z.infer<typeof assetHistoryPage>
export type AssetTopologyPage = z.infer<typeof assetTopologyPage>
