import { translate } from '../../../shared/i18n/runtime'
import { DetailFields, type DetailField } from '../../../shared/components/DetailFields'
import { openDetail } from '../../../shared/detail/store'
import { useDetailAction } from '../../../shared/detail/useDetailAction'
import { catalogFields } from './labels'
import { timestamp } from '../../../shared/display/time'
import { canExecute, projectURL } from '../../session/project'
import { sessionSnapshot } from '../../session/store'
import { catalogCollection } from '../collection'
import { showCatalogEditor } from './publish'
import { showCatalogHistory } from './history'
import { LaunchForm } from '../launch/LaunchForm'
import type { CatalogTemplate } from '../schema'
import { retireTemplate } from './api'

export function showCatalogTemplate(item: CatalogTemplate) {
  const base = projectURL() + '/service-catalog/' + encodeURIComponent(item.id)
  const admin = sessionSnapshot()?.project.role === 'admin'
  openDetail(item.title, (stamp) => <TemplatePanel base={base} stamp={stamp} item={item} admin={admin} launchable={canExecute()} />)
}

function TemplatePanel({ base, stamp, item, admin, launchable }:
  { base: string; stamp: number; item: CatalogTemplate; admin: boolean; launchable: boolean }) {
  const { busy, run } = useDetailAction(stamp)
  const fields: DetailField[] = [[translate('ui.template_id'), item.id], [translate('ui.released_version'), item.version], [translate('ui.status'), item.enabled ? translate('ui.enabled') : translate('ui.disabled_a8c3698b')],
    ...Object.entries(catalogFields).slice(1).map(([field, label]): DetailField => [label, item[field as keyof typeof catalogFields]]),
    [translate('ui.release_time'), timestamp(item.published_at)]]

  function retire() {
    if (!window.confirm(translate('ui.once_disabled_new_applications_to_use_this_template_will_be_disco'))) return
    void run(() => retireTemplate(base, item.revision),
      (saved) => { void catalogCollection.refresh(); showCatalogTemplate(saved) })
  }

  return <>
    <DetailFields fields={fields} />
    {launchable && item.enabled ? <LaunchForm base={base} item={item} stamp={stamp} /> : null}
    {admin ? <div className="row-actions">
      <button type="button" onClick={() => showCatalogEditor(item, showCatalogTemplate)}>{translate('ui.release_new_editions')}</button>
      <button type="button" onClick={() => showCatalogHistory(item, base)}>{translate('ui.view_history_version')}</button>
      {item.enabled ? <button type="button" disabled={busy} onClick={retire}>{translate('ui.disable_template')}</button> : null}
    </div> : null}
  </>
}
