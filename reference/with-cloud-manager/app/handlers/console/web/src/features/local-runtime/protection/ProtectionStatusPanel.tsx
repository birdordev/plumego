import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import type { LocalResource } from '../api'
import { RepositoryAudit } from './RepositoryAudit'
import { dateText } from '../format'

const statuses = {
  waiting: translate('protection_status.waiting'),
  unreadable: translate('protection_status.unreadable'),
  running: translate('protection_status.running'),
  interrupted: translate('protection_status.interrupted'),
  complete: translate('protection_status.complete'),
  capture_failed: translate('protection_status.capture_failed'),
  remote_failed: translate('protection_status.remote_failed'),
  overdue: translate('protection_status.overdue'),
}

const quotaLimits = {
  snapshot_count: translate('protection_status.snapshot_count'),
  snapshot_bytes: translate('protection_status.snapshot_bytes'),
}

const remoteVerification = {
  manifest: translate('protection_status.remote_manifest_verified'),
  payload: translate('protection_status.remote_payload_verified'),
  unknown: translate('protection_status.remote_verification_unknown'),
}

export function ProtectionStatusPanel({ resources, current }: { resources: LocalResource[]; current: boolean }) {
  const schedules = resources.filter((resource) => resource.kind === 'protection-schedule' && resource.protection)
  if (schedules.length === 0) return null
  return <section>
    <h3>{translate('protection_status.title')}</h3>
    <ConsoleTable columns={[translate('ui.name'), translate('ui.status'), translate('protection_status.last_attempt'),
      translate('protection_status.last_success'), translate('protection_status.point'), translate('protection_status.next_due')]}
      rows={schedules.map(({ id, name, protection }) => {
        const receipt = protection?.receipt
        const point = receipt?.current.recovery_point ?? receipt?.last_success?.recovery_point
        const latest = receipt?.current
        const lastSuccess = receipt?.last_success
        return {
          key: id,
          cells: [
            <>{name}{protection?.audit && <RepositoryAudit audit={protection.audit} current={current} />}</>,
            current ? <>{statuses[protection?.status ?? 'unreadable']}
              {protection?.status === 'overdue' && protection.expected_slot &&
                <div>{translate('protection_status.missed_slot', dateText(protection.expected_slot))}</div>}</>
              : translate('protection_status.stale'),
            latest ? <>{dateText(latest.finished_at ?? latest.started_at)}
              {latest.quota_limit && <div>{quotaLimits[latest.quota_limit]}</div>}
              {latest.backup_id && <div><bdi>{latest.backup_id}</bdi></div>}</> : undefined,
            lastSuccess?.remote_sha256 ? <details>
              <summary>{dateText(lastSuccess.finished_at)} <small>{remoteVerification[lastSuccess.remote_verification ?? 'unknown']}</small></summary>
              <code>{lastSuccess.remote_sha256}</code>
            </details> : dateText(lastSuccess?.finished_at),
            point?.id,
            dateText(protection?.next_due ?? receipt?.next_due),
          ],
        }
      })} />
  </section>
}
