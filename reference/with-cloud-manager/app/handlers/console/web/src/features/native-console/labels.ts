import { translate } from '../../shared/i18n/runtime'
export const grantPurposes: Readonly<Partial<Record<string, string>>> = {
  troubleshoot: translate('ui.fault_check'),
  maintenance: translate('ui.maintenance'),
  incident: translate('ui.emergency_disposal'),
}

const uuid = /^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$/
const vncInstanceIDs = new Map([
  ['openstack', uuid],
  ['huawei-ecs', uuid],
  ['tencent-cvm', /^ins-[A-Za-z0-9]{1,124}$/],
  ['alibaba-ecs', /^i-[A-Za-z0-9]{1,126}$/],
])

export function isVNCInstance(provider: string, id: string) {
  return vncInstanceIDs.get(provider)?.test(id) ?? false
}
