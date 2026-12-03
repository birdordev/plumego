import { translate } from '../../shared/i18n/runtime'
import type { Account, AccountChange } from './schema'

const commands = new Map([
  ['tencent-cvm', 'verify-tencent'],
  ['alibaba-ecs', 'verify-alibaba'],
  ['huawei-ecs', 'verify-huawei'],
  ['aws-ec2', 'verify-aws'],
  ['openstack', 'verify-openstack'],
  ['vmware-vsphere', 'verify-vsphere'],
  ['redfish', 'verify-redfish'],
  ['kubernetes-site', 'verify-kubernetes-site'],
])

export const verifyCommand = (id: string) => commands.get(id)
export const priorityClouds = new Set<string>(['tencent-cvm', 'alibaba-ecs', 'huawei-ecs'])
export const scheduleProviders = new Set<string>([...priorityClouds, 'redfish', 'kubernetes-site'])
export const rolloutProviders = new Set<string>([...priorityClouds, 'kubernetes-site'])
export const writableClouds = new Set<string>([...rolloutProviders, 'aws-ec2', 'openstack'])

export const modes: Record<Account['mode'], string> = {
  pending: translate('ui.pending_id_verification'), read_only: translate('ui.read_only'), write_enabled: translate('ui.enabled_for_writing'), suspended: translate('ui.disabled_a8c3698b'), revoked: translate('ui.revoked'),
}

export const actions: Record<AccountChange['action'], string> = {
  rotate: translate('ui.rotate_credential_reference'), suspend: translate('ui.disable_account'), resume: translate('ui.restore_account'), share: translate('ui.add_read_only_share'), unshare: translate('ui.unshare_sharing'),
  'enable-write': translate('ui.enable_cloud_writing'), 'disable-write': translate('ui.close_cloud_writing'),
  transfer: translate('ui.transfer_account_attribution'), 'enable-bare-metal-power': translate('ui.enable_naked_metal_power_operation'), 'disable-bare-metal-power': translate('ui.turning_naked_metal_power_off'),
}
