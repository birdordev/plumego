export const grantPurposes: Readonly<Partial<Record<string, string>>> = {
  troubleshoot: '故障排查',
  maintenance: '维护',
  incident: '应急处置',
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
