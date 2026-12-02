import { translate } from '../../../shared/i18n/runtime'
import { z } from 'zod'
import type { Asset } from '../types'

type PlacementField = { name: string; label: string } & (
  { type: 'text'; pattern: z.ZodString } |
  { type: 'number'; min: number; max: number; step: number } |
  { type: 'select'; options: readonly [string, ...string[]] }
)

type Placement = {
  policy: string
  engine?: 'postgresql' | 'sqlserver'
  fields: readonly PlacementField[]
  storageType?: string
  namePattern: RegExp
  nameMax: number
  timeStep: string
}

const uuid = z.string().regex(/^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/)
const code = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]{0,95}$/)
const vpc = z.string().regex(/^vpc-[a-z0-9]{1,123}$/)
const zone = { name: 'zone', label: translate('ui.availability_zone'), type: 'text', pattern: code } as const
const flavor = { name: 'flavor', label: translate('ui.database_specifications'), type: 'text', pattern: code } as const
const name = /^[A-Za-z][A-Za-z0-9_.-]{3,63}$/

const nameWithoutDot = /^[A-Za-z][A-Za-z0-9_-]{3,63}$/
const huaweiFields = [
  { name: 'vpc_id', label: translate('ui.target_vpc_id'), type: 'text', pattern: uuid },
  { name: 'subnet_id', label: translate('ui.network_id_of_the_subnet'), type: 'text', pattern: uuid },
  zone, flavor,
  { name: 'security_group_id', label: translate('ui.security_team_id'), type: 'text', pattern: uuid },
] satisfies readonly PlacementField[]

const huawei: Placement = {
  policy: translate('ui.restore_into_the_dedicated_vpc_specified_in_the_operations_config'),
  storageType: 'CLOUDSSD', namePattern: name, nameMax: 64, timeStep: '0.001',
  fields: [
    ...huaweiFields,
    { name: 'storage_gib', label: translate('ui.cludsd_capacity_gib'), type: 'number', min: 20, max: 10000, step: 10 },
  ],
}

const huaweiByEngine = new Map<string, Placement>([
  ['mysql', huawei],
  ['postgresql', {
    ...huawei, engine: 'postgresql', namePattern: nameWithoutDot,
    fields: [...huaweiFields, { name: 'storage_gib', label: translate('ui.cludsd_capacity_gib'), type: 'number', min: 40, max: 4000, step: 10 }],
  }],
  ['sqlserver', {
    ...huawei, engine: 'sqlserver', namePattern: nameWithoutDot, storageType: 'ULTRAHIGH',
    fields: [...huaweiFields, { name: 'storage_gib', label: translate('ui.capacity_gib'), type: 'number', min: 40, max: 10000, step: 10 }],
  }],
])

const alibaba: Placement = {
  policy: translate('ui.clone_an_alibaba_cloud_basic_edition_mysql_essd_instance_after_re'),
  storageType: 'cloud_essd', namePattern: nameWithoutDot, nameMax: 64, timeStep: '1',
  fields: [
    { name: 'vpc_id', label: translate('ui.target_vpc_id'), type: 'text', pattern: vpc },
    { name: 'subnet_id', label: translate('ui.target_vswitch_id'), type: 'text', pattern: z.string().regex(/^vsw-[a-z0-9]{1,123}$/) },
    zone, flavor,
    { name: 'storage_gib', label: translate('ui.cloud_essd_capacity_gib'), type: 'number', min: 20, max: 64000, step: 5 },
  ],
}

const alibabaCloudDiskRecovery: Placement = {
  ...alibaba, storageType: undefined,
  policy: translate('ui.restore_into_the_dedicated_vpc_specified_in_the_operations_config'),
  fields: [
    ...alibaba.fields.filter((field) => field.name !== 'storage_gib'),
    { name: 'storage_type', label: translate('ui.target_disk_type'), type: 'select', options: ['cloud_essd', 'cloud_essd2', 'cloud_essd3', 'general_essd'] },
    { name: 'storage_gib', label: translate('ui.capacity_gib'), type: 'number', min: 20, max: 64000, step: 5 },
  ],
}

const alibabaByEngine = new Map<string, { idPrefix: string; placement: Placement }>([
  ['mysql', { idPrefix: 'rm-', placement: alibaba }],
  ['postgresql', { idPrefix: 'pgm-', placement: { ...alibabaCloudDiskRecovery, engine: 'postgresql' } }],
  ['sqlserver', { idPrefix: 'rm-', placement: { ...alibabaCloudDiskRecovery, engine: 'sqlserver' } }],
])

const tencentNetworkFields = [
  { name: 'vpc_id', label: translate('ui.target_vpc_id'), type: 'text', pattern: vpc },
  { name: 'subnet_id', label: translate('ui.target_subnet_id'), type: 'text', pattern: z.string().regex(/^subnet-[a-z0-9]{1,120}$/) },
  zone,
  { name: 'security_group_id', label: translate('ui.security_team_id'), type: 'text', pattern: z.string().regex(/^sg-[a-z0-9]{1,124}$/) },
] satisfies readonly PlacementField[]

const tencentCPU = { name: 'cpu', label: translate('ui.cpu_number'), type: 'number', min: 1, max: 256, step: 1 } as const
const tencentMemory = { name: 'memory_mib', label: translate('ui.memory_mib'), type: 'number', min: 1, max: 4194304, step: 1 } as const

const tencent: Placement = {
  policy: translate('ui.create_a_pay_as_you_go_two_node_mysql_instance_with_local_ssds_in'),
  storageType: 'local_ssd', namePattern: /^[A-Za-z][A-Za-z0-9_.-]{3,59}$/, nameMax: 60, timeStep: '1',
  fields: [
    ...tencentNetworkFields,
    { name: 'flavor', label: translate('ui.database_specifications'), type: 'select', options: ['UNIVERSAL', 'EXCLUSIVE'] },
    tencentCPU, tencentMemory,
    { name: 'storage_gib', label: translate('ui.local_ssd_capacity_gib'), type: 'number', min: 1, max: 64000, step: 1 },
  ],
}

const tencentPostgres: Placement = {
  policy: translate('ui.restore_into_the_dedicated_vpc_specified_in_the_operations_config'),
  engine: 'postgresql', namePattern: nameWithoutDot, nameMax: 59, timeStep: '1',
  fields: [
    ...tencentNetworkFields, flavor, tencentCPU, { ...tencentMemory, min: 1024, step: 1024 },
    { name: 'storage_type', label: translate('ui.target_disk_type'), type: 'select', options: ['PHYSICAL_LOCAL_SSD', 'CLOUD_PREMIUM', 'CLOUD_SSD', 'CLOUD_HSSD'] },
    { name: 'storage_gib', label: translate('ui.capacity_gib'), type: 'number', min: 10, max: 64000, step: 10 },
  ],
}

export function recoveryPlacement(asset: Asset): Placement | undefined {
  if (!asset.database_instance) return undefined
  const { product, engine } = asset.database_instance
  if (asset.provider === 'huawei-ecs' && product === 'huawei-rds') return huaweiByEngine.get(engine)
  if (asset.provider === 'tencent-cvm' && product === 'tencent-postgresql' && engine === 'postgresql' && asset.id.startsWith('postgres-')) return tencentPostgres
  if (asset.provider === 'alibaba-ecs' && product === 'alibaba-rds') {
    const recovery = alibabaByEngine.get(engine)
    return recovery && asset.id.startsWith(recovery.idPrefix) ? recovery.placement : undefined
  }
  if (engine !== 'mysql') return undefined
  if (asset.provider === 'tencent-cvm' && product === 'tencent-cdb' && asset.id.startsWith('cdb-')) return tencent
  return undefined
}

export function placementSchema(fields: readonly PlacementField[]) {
  return z.object(Object.fromEntries(fields.map((field) => [field.name, field.type === 'number'
    ? z.number().int().min(field.min).max(field.max).multipleOf(field.step)
    : field.type === 'select' ? z.enum(field.options) : field.pattern])))
}
