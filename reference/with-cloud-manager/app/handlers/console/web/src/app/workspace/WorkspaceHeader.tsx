import { translate } from '../../shared/i18n/runtime'
import type { Session } from '../../features/session/store'
import { ConsoleIcon } from '../../shared/components/ConsoleIcon'
import { LanguageSelect } from '../../shared/i18n/LanguageSelect'
import { routes, type View } from '../routes/registry'
import { PageLink } from './PageLink'
import { viewPresentation } from './navigation'
import { tenantProjectsHref, workspaceHref } from '../../shared/navigation/workspace-link'

const roleLabel = { viewer: translate('ui.viewer'), operator: translate('ui.operator'), approver: translate('ui.approver'), admin: translate('ui.administrator') } as const

type Props = {
  session: Session
  view: View
  filters: string
  ending: boolean
  refreshing: boolean
  onRefresh?: () => void
  onProject: (id: string) => void
  onLogout: () => Promise<void>
}

export function WorkspaceHeader({ session: { profile, project }, view, filters, ending, refreshing, onRefresh, onProject, onLogout }: Props) {
  const identity = profile.tenant + ' / ' + profile.principal
  const href = workspaceHref(project.id, view, filters)
  return <header className="workspace-header">
    <div className="workspace-heading">
      <div className="workspace-title">
        <h1 id="title">{routes[view].title}</h1>
        <PageLink key={href} href={href} />
      </div>
      <p className="workspace-intro">{viewPresentation[view].intro}</p>
    </div>
    <div className="workspace-toolbar">
      <label className="project-label">
        <span>{translate('ui.current_project')}</span>
        <select id="project" aria-label={translate('ui.current_project')} value={project.id} onChange={(event) => onProject(event.target.value)}>
          {profile.projects.map((item) => <option key={item.id} value={item.id}>{item.id}</option>)}
        </select>
      </label>
      <div className="workspace-user">
        <p id="identity" className="identity" title={identity}>{identity}</p>
        <span className="workspace-role">{roleLabel[project.role]}</span>
      </div>
      <div className="workspace-actions">
        {profile.tenant_admin ? <a href={tenantProjectsHref()}>{translate('ui.tenant_project_management')}</a> : null}
        <LanguageSelect />
        {onRefresh && <button type="button" className="workspace-refresh" disabled={refreshing} onClick={onRefresh}>
          <ConsoleIcon name="refresh" />{refreshing ? translate('ui.refreshing') : translate('ui.refresh_list')}
        </button>}
        <button type="button" id="logout" className="icon-button" title={translate('ui.sign_out')} aria-label={translate('ui.sign_out')}
          disabled={ending} onClick={() => void onLogout()}><ConsoleIcon name="logout" /></button>
      </div>
    </div>
  </header>
}
