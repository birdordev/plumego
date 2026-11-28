import { translate } from '../i18n/runtime'
export const providerOptions = [
  ['tencent-cvm', translate('ui.cvm')],
  ['alibaba-ecs', translate('ui.ariane_ecs')],
  ['huawei-ecs', translate('ui.the_clouds_the_ecs')],
  ['aws-ec2', 'AWS EC2'],
  ['openstack', 'OpenStack'],
  ['vmware-vsphere', 'VMware vSphere'],
  ['redfish', 'Redfish'],
] as const

const names = new Map<string, string>(providerOptions)

export function providerName(id: string) {
  return names.get(id) ?? id
}
