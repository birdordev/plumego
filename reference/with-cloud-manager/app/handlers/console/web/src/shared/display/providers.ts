import { translate } from '../i18n/runtime'
export const providerOptions = [
  ['tencent-cvm', translate('provider.tencent_cvm')],
  ['alibaba-ecs', translate('provider.alibaba_ecs')],
  ['huawei-ecs', translate('provider.huawei_ecs')],
  ['aws-ec2', translate('provider.aws_ec2')],
  ['openstack', translate('provider.openstack')],
  ['vmware-vsphere', translate('provider.vmware_vsphere')],
  ['redfish', translate('provider.redfish')],
  ['kubernetes-site', translate('provider.kubernetes_site')],
] as const

const names = new Map<string, string>(providerOptions)

export function providerName(id: string) {
  return names.get(id) ?? id
}
