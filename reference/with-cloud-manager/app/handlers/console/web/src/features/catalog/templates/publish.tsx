import { translate } from '../../../shared/i18n/runtime'
import { DetailForm } from '../../../shared/detail/DetailForm'
import { openDetail } from '../../../shared/detail/store'
import { catalogFields } from './labels'
import { projectURL } from '../../session/project'
import { catalogCollection } from '../collection'
import type { CatalogTemplate } from '../schema'
import { publishTemplate } from './api'

const idPattern = '[a-z0-9][a-z0-9\\-]{0,63}'

export function showCatalogEditor(item: CatalogTemplate | undefined, onSaved: (item: CatalogTemplate) => void) {
  const target = projectURL() + '/service-catalog' + (item ? '/' + encodeURIComponent(item.id) : '')
  openDetail(item ? translate('ui.release_new_editions') : translate('ui.publishing_templates'), (stamp) => (
    <DetailForm stamp={stamp} submitLabel={translate('ui.confirm_release')}
      onSubmit={(data) => publishTemplate(target, JSON.stringify(Object.fromEntries(data)), item?.revision)} onSaved={(saved) => { void catalogCollection.refresh(); onSaved(saved) }}>
      {!item ? <label>{translate('ui.template_id')}<input name="id" required maxLength={64} pattern={idPattern} /></label> : null}
      {Object.entries(catalogFields).map(([field, label]) => <label key={field}>{label}
        <input name={field} required defaultValue={item?.[field as keyof typeof catalogFields]} maxLength={field === 'title' ? 120 : 128} />
      </label>)}
    </DetailForm>
  ))
}
