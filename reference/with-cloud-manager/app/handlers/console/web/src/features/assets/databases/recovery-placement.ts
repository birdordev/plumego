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
  fields: readonly PlacementField[]
  storageType: string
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

const huawei: Placement = {
  policy: translate('ui.restore_into_the_dedicated_vpc_specified_in_the_operations_config'),
  storageType: 'CLOUDSSD', namePattern: name, nameMax: 64, timeStep: '0.001',
  fields: [
    { name: 'vpc_id', label: translate('ui.target_vpc_id'), type: 'text', pattern: uuid },
    { name: 'subnet_id', label: translate('ui.network_id_of_the_subnet'), type: 'text', pattern: uuid },
    zone, flavor,
    { name: 'security_group_id', label: translate('ui.security_team_id'), type: 'text', pattern: uuid },
    { name: 'storage_gib', label: translate('ui.cludsd_capacity_gib'), type: 'number', min: 20, max: 10000, step: 10 },
  ],
}

const alibaba: Placement = {
  policy: translate('ui.clone_an_alibaba_cloud_basic_edition_mysql_essd_instance_after_re'),
  storageType: 'cloud_essd', namePattern: /^[A-Za-z][A-Za-z0-9_-]{3,63}$/, nameMax: 64, timeStep: '1',
  fields: [
    { name: 'vpc_id', label: translate('ui.target_vpc_id'), type: 'text', pattern: vpc },
    { name: 'subnet_id', label: translate('ui.target_vswitch_id'), type: 'text', pattern: z.string().regex(/^vsw-[a-z0-9]{1,123}$/) },
    zone, flavor,
    { name: 'storage_gib', label: translate('ui.cloud_essd_capacity_gib'), type: 'number', min: 20, max: 64000, step: 5 },
  ],
}

const tencent: Placement = {
  policy: translate('ui.create_a_pay_as_you_go_two_node_mysql_instance_with_local_ssds_in'),
  storageType: 'local_ssd', namePattern: /^[A-Za-z][A-Za-z0-9_.-]{3,59}$/, nameMax: 60, timeStep: '1',
  fields: [
    { name: 'vpc_id', label: translate('ui.target_vpc_id'), type: 'text', pattern: vpc },
    { name: 'subnet_id', label: translate('ui.target_subnet_id'), type: 'text', pattern: z.string().regex(/^subnet-[a-z0-9]{1,120}$/) },
    zone,
    { name: 'flavor', label: translate('ui.database_specifications'), type: 'select', options: ['UNIVERSAL', 'EXCLUSIVE'] },
    { name: 'security_group_id', label: translate('ui.security_team_id'), type: 'text', pattern: z.string().regex(/^sg-[a-z0-9]{1,124}$/) },
    { name: 'cpu', label: translate('ui.cpu_number'), type: 'number', min: 1, max: 256, step: 1 },
    { name: 'memory_mib', label: translate('ui.memory_mib'), type: 'number', min: 1, max: 4194304, step: 1 },
    { name: 'storage_gib', label: translate('ui.local_ssd_capacity_gib'), type: 'number', min: 1, max: 64000, step: 1 },
  ],
}

export function recoveryPlacement(asset: Asset): Placement | undefined {
  if (asset.database_instance?.engine !== 'mysql') return undefined
  const product = asset.database_instance.product
  if (asset.provider === 'tencent-cvm' && product === 'tencent-cdb' && asset.id.startsWith('cdb-')) return tencent
  if (asset.provider === 'alibaba-ecs' && product === 'alibaba-rds') return alibaba
  if (asset.provider === 'huawei-ecs' && product === 'huawei-rds') return huawei
  return undefined
}

export function placementSchema(fields: readonly PlacementField[]) {
  return z.object(Object.fromEntries(fields.map((field) => [field.name, field.type === 'number'
    ? z.number().int().min(field.min).max(field.max).multipleOf(field.step)
    : field.type === 'select' ? z.enum(field.options) : field.pattern])))
}
