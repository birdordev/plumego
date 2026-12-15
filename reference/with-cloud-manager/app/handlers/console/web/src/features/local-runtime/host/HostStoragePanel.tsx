import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { dateText } from '@/shared/display/monitoring-values'
import { translate } from '@/shared/i18n/runtime'
import { readSnapshot } from '../api'
import type { LocalOperation } from '../delivery/api'
import { operationActionLabel } from '../delivery/labels'
import { HostCrossPoolRestores } from './HostCrossPoolRestores'
import { HostSnapshotRetention } from './HostSnapshotRetention'
import { HostThinSnapshots } from './HostThinSnapshots'
import { HostThinPools } from './HostThinPools'
import { HostVolumeGroups } from './HostVolumeGroups'
import { useHostPlan } from './HostPlanPreview'
import { formatHostMetric } from './metrics'
import type { HostDetails } from './schema'

const missing = () => translate('host.sample_missing')
const bootStatus = {
  enabled: () => translate('host_storage.boot_enabled'),
  disabled: () => translate('host_storage.boot_disabled'),
  unavailable: () => translate('host_storage.boot_unavailable'),
} as const
const growthStatus = {
  ready: () => translate('host_storage.grow_ready'),
  full: () => translate('host_storage.grow_full'),
  unavailable: () => translate('host_storage.grow_unavailable'),
} as const
const membershipStatus = {
  uninitialized: () => translate('host_storage.lvm_uninitialized'),
  attached: () => translate('host_storage.lvm_member_attached'),
  detached: () => translate('host_storage.lvm_member_detached'),
  unavailable: () => translate('host_storage.lvm_member_unavailable'),
} as const
const capacity = (size?: number) => formatHostMetric(size, 'bytes')
const access = (readOnly?: boolean) => readOnly === undefined ? missing()
  : readOnly ? translate('host_storage.read_only') : translate('host_storage.read_write')

function StorageTables({ details, operation, showActions }: {
  details: HostDetails; operation: ReturnType<typeof useHostPlan>; showActions: boolean
}) {
  const storage = details.storage
  if (!storage) return <p>{missing()}</p>
  const devices = Object.entries(storage.devices)
  const mounts = Object.entries(storage.mounts)
  const showMembership = mounts.some(([, mount]) => mount.membership !== undefined)
  const showGrowth = mounts.some(([, mount]) => mount.growth !== undefined)
  const deviceRows = devices.flatMap(([name, device]) => [
    {
      key: name,
      cells: [
        <bdi>{name}</bdi>, device?.number, capacity(device?.size_bytes), access(device?.read_only),
        device?.logical_block_size === undefined ? missing() : capacity(device.logical_block_size),
        !device ? missing() : device.partition ? translate('host_storage.partition')
          : device.removable === true ? translate('host_storage.removable')
          : device.removable === false ? translate('host_storage.fixed') : translate('host_storage.disk'),
      ],
    },
    ...(device?.partitions ?? []).map((part) => ({
      key: name + '/' + part.name,
      cells: [<bdi>{name} / {part.name}</bdi>, part.number, capacity(part.size_bytes), access(part.read_only),
        undefined, translate('host_storage.partition')],
    })),
  ])
  return <>
    {devices.some(([, device]) => device?.partial) && <p role="status">{translate('host_storage.partial')}</p>}
    {devices.length > 0 && <>
      <h5>{translate('host_storage.devices')}</h5>
      <ConsoleTable columns={[
        translate('host_storage.device'), translate('host_storage.number'), translate('host.filesystem_total'),
        translate('host_storage.access'), translate('host_storage.block_size'), translate('host_storage.type'),
      ]} rows={deviceRows} />
    </>}
    <HostThinPools groups={storage.volume_groups} operation={operation} showActions={showActions} />
    <HostVolumeGroups groups={storage.volume_groups} operation={operation} showActions={showActions} />
    <HostThinSnapshots groups={storage.volume_groups} operation={operation} showActions={showActions} />
    <HostCrossPoolRestores groups={storage.volume_groups} operation={operation} showActions={showActions} />
    <HostSnapshotRetention groups={storage.volume_groups} operation={operation} showActions={showActions} />
    {mounts.length > 0 && <>
      <h5>{translate('host_storage.mounts')}</h5>
      <ConsoleTable columns={[
        translate('host_storage.mount'), translate('host_storage.filesystem'), translate('host_storage.device'),
        translate('host_storage.access'), translate('host.filesystem_available'), translate('host.filesystem_total'),
        translate('host_storage.boot'),
        ...(showMembership ? [translate('host_storage.lvm_membership')] : []),
        ...(showGrowth ? [translate('host_storage.grow')] : []),
        ...(showActions ? [translate('ui.actions')] : []),
      ]} rows={mounts.map(([name, mount]) => {
        const sample = details.filesystems?.[name]
        const cells = mount.state === 'mounted' ? [
          <bdi>{name}</bdi>, mount.filesystem, mount.device ? <bdi>{mount.device} ({mount.number})</bdi> : mount.number,
          access(mount.read_only), capacity(sample?.available_bytes), capacity(sample?.total_bytes),
        ] : [
          <bdi>{name}</bdi>, mount.state === 'absent' ? translate('host_storage.unmounted') : missing(),
          undefined, undefined, undefined, undefined,
        ]
        cells.push(mount.boot ? bootStatus[mount.boot]() : undefined)
        if (showMembership) cells.push(mount.membership ? membershipStatus[mount.membership]() : undefined)
        if (showGrowth) cells.push(mount.growth ? growthStatus[mount.growth]() : undefined)
        if (showActions) cells.push(<>
          {[mount.plan, mount.boot_plan, mount.growth_plan, mount.membership_plan].map((plan) => plan && <button key={plan.action} type="button" disabled={operation.pending}
            onClick={() => operation.choose(plan)}>{operationActionLabel(plan.kind, plan.action)}</button>)}
        </>)
        return { key: name, cells }
      })} />
    </>}
  </>
}

export function HostStoragePanel({ target, resource, canManage, saved }: {
  target: string; resource: string; canManage: boolean; saved: (entry: LocalOperation) => void
}) {
  const result = useMonitorRead(target, readSnapshot, 30_000)
  const snapshot = result?.data
  const host = snapshot?.resources.find((item) => item.id === resource && item.kind === 'linux-host')
  const storage = host?.host?.storage
  const plans = [
    ...Object.values(storage?.mounts ?? {}).flatMap(({ plan, boot_plan, growth_plan, membership_plan }) =>
      [plan, boot_plan, growth_plan, membership_plan]),
    ...Object.values(storage?.volume_groups ?? {}).flatMap(({ plan, thin_volumes, thin_pools, thin_snapshots, thin_snapshot_retention, cross_pool_restores }) =>
      [plan, ...Object.values(thin_volumes ?? {}).map((volume) => volume.plan),
        ...Object.values(thin_pools ?? {}).map((pool) => pool.plan),
        ...Object.values(thin_snapshots ?? {}).map((snapshot) => snapshot.plan),
        ...Object.values(thin_snapshot_retention ?? {}).map((snapshot) => snapshot.plan),
        ...Object.values(cross_pool_restores ?? {}).map((restore) => restore.plan)]),
  ].filter((item) => item !== undefined)
  const available = canManage && snapshot?.status === 'online' && snapshot.observed_at !== undefined &&
    Date.now() - Date.parse(snapshot.observed_at) < 90_000
  const operation = useHostPlan(target, saved, available, plans)
  return <section aria-label={translate('host_storage.title')}>
    <h4>{translate('host_storage.title')}</h4>
    {!result && <p role="status">{translate('ui.loading_21bd738e')}</p>}
    {result?.failed && <p role="alert">{requestErrorMessage(result.error)}</p>}
    {host?.utilization && <p>{translate('host.observed_at')} <time dateTime={host.utilization.measured_at}>
      {dateText(host.utilization.measured_at)}</time></p>}
    {snapshot && snapshot.status !== 'online' && <p role="status">{translate('host_storage.offline')}</p>}
    {host?.host ? <StorageTables details={host.host} operation={operation} showActions={available && plans.length > 0} />
      : snapshot && <p>{missing()}</p>}
    {operation.preview}
  </section>
}
