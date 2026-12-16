import { showAlert } from '@/features/alerts/detail'
import { sessionSnapshot } from '@/features/session/store'
import { DetailFields } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import { workspaceHref } from '@/shared/navigation/workspace-link'
import { dateText } from '../format'
import { durationCell, resultCell } from '../recovery-ledger/RecoveryLedgerTable'
import { recoveryStatusLabel } from '../recovery-ledger/labels'
import type { ProjectProtectionSummary } from './api'

export function ProjectProtection({ data, name }: { data: ProjectProtectionSummary; name: string }) {
  const project = sessionSnapshot()?.project.id
  const { connector, backup, restore, alert_id: alert, overdue_alert_id: overdue } = data
  const query = new URLSearchParams({ connector, target: name, kind: 'site-project-data-restore' })
  function operation(row: ProjectProtectionSummary['backup']) {
    if (!row) return translate('project_protection.none')
    const link = new URLSearchParams({ connector, operation: row.id })
    return <>
      {recoveryStatusLabel(row.status)} · <time dateTime={row.created_at}>{dateText(row.created_at)}</time>
      {project && <div><a href={workspaceHref(project, 'local-runtime', link.toString())}><bdi>{row.id}</bdi></a></div>}
    </>
  }
  return <section>
    <h4>{translate('project_protection.title')}</h4>
    <DetailFields fields={[
      [translate('project_protection.backup'), operation(backup)],
      [translate('project_protection.restore'), operation(restore)],
    ]} />
    {restore && <DetailFields fields={[
      [translate('recovery_ledger.rpo'), durationCell(restore.measurement?.observed_rpo_ms, restore.budget?.max_rpo_ms)],
      [translate('recovery_ledger.rto'), durationCell(restore.measurement?.observed_rto_ms, restore.budget?.max_rto_ms)],
      [translate('recovery_ledger.result'), resultCell(restore)],
    ]} />}
    {overdue && <button type="button" onClick={() => showAlert(overdue)}>{translate('project_protection.overdue')}</button>}
    {alert && <button type="button" onClick={() => showAlert(alert)}>{translate('project_protection.alert')}</button>}
    {project && <a href={workspaceHref(project, 'recovery-ledger', query.toString())}>{translate('project_protection.history')}</a>}
  </section>
}
