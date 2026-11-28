import { lazy, Suspense } from 'react'
import type { Profile } from '../../features/session/store'
import { ConsoleBrand } from '../../shared/components/ConsoleBrand'
import { FeatureBoundary } from '../../shared/components/FeatureBoundary'
import { WorkspaceNotice } from '../../shared/feedback/WorkspaceNotice'
import { LanguageSelect } from '../../shared/i18n/LanguageSelect'
import { translate } from '../../shared/i18n/runtime'
import { workspaceHref } from '../../shared/navigation/workspace-link'
import { loadTenantProjects } from '../routes/tenant'

const TenantProjects = lazy(loadTenantProjects)

export function TenantWorkspace({ profile, ending, logout, expireSession }: {
  profile: Profile; ending: boolean; logout: () => Promise<void>; expireSession: () => void
}) {
  const project = profile.projects[0]
  return <main className="tenant-workspace">
    <header className="workspace-header">
      <div className="workspace-heading">
        <ConsoleBrand />
        <div className="workspace-title"><h1>{translate('ui.tenant_project_management')}</h1></div>
        <p className="workspace-intro">{profile.tenant} / {profile.principal}</p>
      </div>
      <div className="workspace-toolbar">
        {project ? <a href={workspaceHref(project.id, 'overview')}>{translate('ui.back_to_project_workspace')}</a> : null}
        <LanguageSelect />
        <button type="button" disabled={ending} onClick={() => void logout()}>{translate('ui.sign_out')}</button>
      </div>
    </header>
    <WorkspaceNotice />
    <div className="workspace-page">
      <FeatureBoundary message={translate('ui.could_not_load_the_page_refresh_to_try_again')}>
        <Suspense fallback={<p role="status">{translate('ui.loading_page')}</p>}>
          <TenantProjects profile={profile} expireSession={expireSession} />
        </Suspense>
      </FeatureBoundary>
    </div>
  </main>
}
